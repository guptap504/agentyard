// Package userns lets a non-root agent in a rootless Docker container
// share folders with this user, with no root anywhere.
//
// Rootless Docker maps this user to the container's root and the
// container's other users to subordinate uids (/etc/subuid): the agent
// (uid 1000 inside) is a uid such as 100999 here, which can't write the
// project folder, and whose files this user can't change. So:
//   - Share gives that uid access through POSIX ACLs (which a file's owner
//     sets without privilege), with default entries so that what either
//     side creates stays open to both;
//   - Reclaim gives the agent's files back to this user. It runs this
//     binary in the engine's user namespace (nsenter, no sudo: this user
//     made it), where this user is uid 0 and the agent is 1000, and chowns
//     1000's files to 0. Outside, they're this user's again.
package userns

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ContainerAgentUID is the agent's uid inside a container.
const ContainerAgentUID = 1000

// POSIX ACL xattr format (linux/posix_acl_xattr.h).
const (
	aclVersion   = 2
	tagUserObj   = 0x01
	tagUser      = 0x02
	tagGroupObj  = 0x04
	tagGroup     = 0x08
	tagMask      = 0x10
	tagOther     = 0x20
	undefined    = 0xFFFFFFFF
	xattrAccess  = "system.posix_acl_access"
	xattrDefault = "system.posix_acl_default"
)

type entry struct {
	tag, perm uint16
	id        uint32
}

func encode(in []entry) []byte {
	es := append([]entry(nil), in...)
	sort.Slice(es, func(i, j int) bool {
		if es[i].tag != es[j].tag {
			return es[i].tag < es[j].tag
		}
		return es[i].id < es[j].id
	})
	b := make([]byte, 4, 4+8*len(es))
	binary.LittleEndian.PutUint32(b, aclVersion)
	for _, e := range es {
		b = binary.LittleEndian.AppendUint16(b, e.tag)
		b = binary.LittleEndian.AppendUint16(b, e.perm)
		b = binary.LittleEndian.AppendUint32(b, e.id)
	}
	return b
}

func decode(b []byte) ([]entry, error) {
	if len(b) < 4 || (len(b)-4)%8 != 0 || binary.LittleEndian.Uint32(b) != aclVersion {
		return nil, errors.New("not a POSIX ACL")
	}
	var es []entry
	for i := 4; i < len(b); i += 8 {
		es = append(es, entry{binary.LittleEndian.Uint16(b[i:]), binary.LittleEndian.Uint16(b[i+2:]), binary.LittleEndian.Uint32(b[i+4:])})
	}
	return es, nil
}

// merged is an ACL (the existing one, else the one mode makes) with uids
// given perm, and its mask recomputed to cover every named entry and the
// owning group; with noExec (a file its owner can't run), never x.
func merged(old []entry, mode fs.FileMode, users map[uint32]uint16, noExec bool) []entry {
	if len(old) == 0 {
		m := uint16(mode.Perm())
		old = []entry{{tagUserObj, m >> 6 & 7, undefined}, {tagGroupObj, m >> 3 & 7, undefined}, {tagOther, m & 7, undefined}}
	}
	var out []entry
	mask := uint16(0)
	for _, e := range old {
		switch {
		case e.tag == tagMask:
			continue
		case e.tag == tagUser:
			if _, ok := users[e.id]; ok {
				continue
			}
		}
		if e.tag == tagUser || e.tag == tagGroup || e.tag == tagGroupObj {
			mask |= e.perm
		}
		out = append(out, e)
	}
	for id, p := range users {
		out = append(out, entry{tagUser, p, id})
		mask |= p
	}
	if noExec {
		mask &^= 1
	}
	return append(out, entry{tagMask, mask, undefined})
}

// Share gives uid access to dir and everything in it: read and write
// (and search on folders and executables) when write, else read. With
// write, each folder's default ACL also gives uid and owner (this user)
// full access to what's created in it later, by either side.
func Share(dir string, uid int, write bool) error {
	owner := uint32(os.Getuid())
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return nil // the agent's own private folder: Reclaim first
			}
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // a link has no ACL of its own
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if st, ok := statOwner(info); ok && st != owner {
			return nil // not this user's: only its owner can set an ACL
		}
		if !write {
			// Already readable by everyone (layers, agentyard's own
			// files): nothing to add.
			m := info.Mode().Perm()
			if m&0o004 != 0 && (!d.IsDir() || m&0o001 != 0) {
				return nil
			}
		}
		perm := uint16(4) // r
		if write {
			perm |= 2
		}
		// The owner's x bit (with an ACL, the group bits are its mask).
		exec := d.IsDir() || info.Mode().Perm()&0o100 != 0
		if exec {
			perm |= 1
		}
		old, _ := getACL(p, xattrAccess)
		if err := update(p, xattrAccess, old, merged(old, info.Mode(), map[uint32]uint16{uint32(uid): perm}, !exec)); err != nil {
			return err
		}
		if d.IsDir() && write {
			oldDef, _ := getACL(p, xattrDefault)
			if err := update(p, xattrDefault, oldDef, merged(oldDef, info.Mode()|0o700, map[uint32]uint16{uint32(uid): 7, owner: 7}, false)); err != nil {
				return err
			}
		}
		return nil
	})
}

// update sets an ACL unless it's that already (a start shares again,
// and most files are shared from the last one).
func update(p, name string, old, acl []entry) error {
	if old != nil && string(encode(old)) == string(encode(acl)) {
		return nil
	}
	if err := setACL(p, name, acl); err != nil {
		return fmt.Errorf("sharing %s with the agent: %w", p, err)
	}
	return nil
}

// HostUID is the uid that the container uid id is on this machine, from
// a uid_map ("inside outside count" lines), or -1.
func HostUID(uidMap string, id int) int {
	for _, l := range strings.Split(uidMap, "\n") {
		f := strings.Fields(l)
		if len(f) != 3 {
			continue
		}
		in, e1 := strconv.Atoi(f[0])
		out, e2 := strconv.Atoi(f[1])
		n, e3 := strconv.Atoi(f[2])
		if e1 == nil && e2 == nil && e3 == nil && id >= in && id < in+n {
			return out + id - in
		}
	}
	return -1
}

// ChownBack, run in the engine's user namespace, gives every file of
// ContainerAgentUID under dirs to uid 0 (this user, outside).
func ChownBack(dirs []string) error {
	var errs []error
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			uid, gid, ok := statIDs(info)
			if !ok || (uid != ContainerAgentUID && gid != ContainerAgentUID) {
				return nil
			}
			nu, ng := uid, gid
			if uid == ContainerAgentUID {
				nu = 0
			}
			if gid == ContainerAgentUID {
				ng = 0
			}
			if err := os.Lchown(p, nu, ng); err != nil {
				errs = append(errs, err)
			}
			return nil
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
