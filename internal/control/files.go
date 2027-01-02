package control

import (
	"context"
	"fmt"

	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/vcs"
)

// The app's editor: a project's files, by a path relative to its folder
// (forward slashes on every OS). The daemon reads and writes them
// (internal/projectfs keeps every path inside the folder), here or, for a
// project on a linked host, there over the link. These are the user's
// calls on the control socket only: no agent's MCP tools or guest API
// reach them.
const (
	MethodFileList  = "file_list"  // FileParams → FileList (a Filer daemon only)
	MethodFileRead  = "file_read"  // FileParams → FileContent
	MethodFileWrite = "file_write" // FileWriteParams → FileWritten
	MethodFileStat  = "file_stat"  // FileParams → FileStat
	MethodFilePart  = "file_part"  // FilePartParams → FilePart
	MethodFileNames = "file_names" // FileParams → FileNames, Path unused
	// FileSearchParams → FileFound: a text in the project's files, where
	// they are. One with a session ends the search that the session asked
	// for before it, here and on the project's machine; one whose query is
	// too short to search for (projectfs.Query.Short) only does that.
	MethodFileSearch = "file_search"
)

// FileParams names a project's file or folder: the agent (a name, or an
// address with its host), the machine it's on ("" = this one, or the
// address's), and the path in its folder ("" = the folder).
type FileParams struct {
	Host  string `json:"host,omitempty"`
	Agent string `json:"agent"`
	Path  string `json:"path"`
	// Look is what's read in the folder's place: another branch or worktree
	// of its repo (vcs.Look). Nothing is written there.
	Look string `json:"look,omitempty"`
}

// FilePartParams asks for the bytes of a file of any kind, from Off on, at most
// Max (0: as many as a message takes, projectfs.MaxPart).
type FilePartParams struct {
	FileParams
	Off int64 `json:"off,omitempty"`
	Max int   `json:"max,omitempty"`
}

// FileWriteParams replaces a file's content. With Base, the file must
// still be as Base says (its size and mtime when the editor read it),
// else nothing is written and the answer says Conflict.
type FileWriteParams struct {
	FileParams
	Content string    `json:"content"`
	Base    *FileStat `json:"base,omitempty"`
}

// FileWritten is the file after a write; Conflict: it wasn't written,
// since it changed on disk after Base (the stat is the file's now).
type FileWritten struct {
	FileStat
	Conflict bool `json:"conflict,omitempty"`
}

// FileSearchParams is a text to find in a project's files (Path unused).
// Session is any name the asker keeps to itself: its next search ends this
// one, as each key typed asks for another. The project's files are listed
// once for the searches of a few seconds; Fresh lists them now, as when the
// user starts to search.
type FileSearchParams struct {
	FileParams
	Query   FileQuery `json:"query"`
	Session string    `json:"session,omitempty"`
	Fresh   bool      `json:"fresh,omitempty"`
}

type (
	FileEntry   = projectfs.Entry
	FileList    = projectfs.List
	FileStat    = projectfs.Stat
	FileContent = projectfs.File
	FilePart    = projectfs.Part
	FileNames   = vcs.Names
	FileQuery   = projectfs.Query
	FileMatch   = projectfs.Match
	FileFound   = projectfs.Found
)

// Filer is a daemon that reads and writes its projects' files, and a
// linked host's (asked over the link).
type Filer interface {
	FileList(ctx context.Context, p FileParams) (FileList, error)
	FileRead(ctx context.Context, p FileParams) (FileContent, error)
	FileWrite(ctx context.Context, p FileWriteParams) (FileWritten, error)
	FileStat(ctx context.Context, p FileParams) (FileStat, error)
	FilePart(ctx context.Context, p FilePartParams) (FilePart, error)
	FileNames(ctx context.Context, p FileParams) (FileNames, error)
	FileSearch(ctx context.Context, p FileSearchParams) (FileFound, error)
}

func handleFiles(ctx context.Context, d Daemon, method string, decode func(any) error) (any, error) {
	f, ok := d.(Filer)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", method)
	}
	if method == MethodFileWrite {
		var p FileWriteParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return f.FileWrite(ctx, p)
	}
	if method == MethodFilePart {
		var p FilePartParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return f.FilePart(ctx, p)
	}
	if method == MethodFileSearch {
		var p FileSearchParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return f.FileSearch(ctx, p)
	}
	var p FileParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	switch method {
	case MethodFileList:
		return f.FileList(ctx, p)
	case MethodFileRead:
		return f.FileRead(ctx, p)
	case MethodFileNames:
		return f.FileNames(ctx, p)
	}
	return f.FileStat(ctx, p)
}

func (c *Client) FileList(ctx context.Context, p FileParams) (FileList, error) {
	var r FileList
	err := c.call(ctx, MethodFileList, p, &r)
	return r, err
}

func (c *Client) FileRead(ctx context.Context, p FileParams) (FileContent, error) {
	var r FileContent
	err := c.call(ctx, MethodFileRead, p, &r)
	return r, err
}

func (c *Client) FileWrite(ctx context.Context, p FileWriteParams) (FileWritten, error) {
	var r FileWritten
	// Refused here, with a reason: sent, it would be over the wire's
	// message limit, and the connection would just break.
	if why := projectfs.TooLarge(p.Content); why != "" {
		return r, fmt.Errorf("%s isn't saved: it's %s", p.Path, why)
	}
	err := c.call(ctx, MethodFileWrite, p, &r)
	return r, err
}

func (c *Client) FileStat(ctx context.Context, p FileParams) (FileStat, error) {
	var r FileStat
	err := c.call(ctx, MethodFileStat, p, &r)
	return r, err
}

// FilePart reads some of a file's bytes (MethodFilePart).
func (c *Client) FilePart(ctx context.Context, p FilePartParams) (FilePart, error) {
	var r FilePart
	err := c.call(ctx, MethodFilePart, p, &r)
	return r, err
}

// FileNames is every file of a project, to go to one by its name.
func (c *Client) FileNames(ctx context.Context, p FileParams) (FileNames, error) {
	var r FileNames
	err := c.call(ctx, MethodFileNames, p, &r)
	return r, err
}

// FileSearch finds a text in a project's files (MethodFileSearch).
func (c *Client) FileSearch(ctx context.Context, p FileSearchParams) (FileFound, error) {
	var r FileFound
	err := c.call(ctx, MethodFileSearch, p, &r)
	return r, err
}
