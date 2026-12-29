package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/guptap504/agentyard/internal/sys"
)

// Chromium shuts a page's process in with user namespaces, which some systems
// don't let programs make (Ubuntu since 23.10, but for those with a profile of
// AppArmor's). The other way, chrome-sandbox, has to be root's own. Without
// either Chromium ends itself, with much noise. So it's tried first, and what
// an administrator can do about it said; nothing is ever shown without the
// sandbox.
func sandboxed() error {
	if os.Geteuid() == 0 {
		return errors.New("Chromium's sandbox can't hold a page that runs as root: start agentyard as a user of your own")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	// Ubuntu lets it make one, but not do anything in it.
	c := sys.Command(self, "nothing")
	c.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: syscall.CLONE_NEWUSER, Unshareflags: syscall.CLONE_NEWPID | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
	}
	err = c.Run()
	if _, ran := errors.AsType[*exec.ExitError](err); err == nil || ran {
		return nil
	}
	return errors.New(shutOut(self, err, func(name string) string {
		b, _ := os.ReadFile(filepath.Join("/proc/sys", name))
		return strings.TrimSpace(string(b))
	}))
}

// shutOut says why there's no sandbox, in a line, by the kernel's settings.
func shutOut(self string, err error, setting func(name string) string) string {
	const no = "Chromium's sandbox doesn't work on this computer, and agentyard shows no page without it: "
	allow := func(name, to string) string {
		const file = "/etc/sysctl.d/60-agentyard-browser.conf"
		return fmt.Sprintf("An administrator can allow them, for every program: echo %s=%s | sudo tee %s && sudo sysctl -p %s", name, to, file, file)
	}
	switch {
	case setting("kernel/apparmor_restrict_unprivileged_userns") == "1":
		const file = "/etc/apparmor.d/agentyard-browser"
		return no + "AppArmor lets only programs it knows make user namespaces. An administrator can add this one: " +
			`printf 'abi <abi/4.0>,\ninclude <tunables/global>\nprofile agentyard-browser "%s" flags=(unconfined) {\n  userns,\n}\n' '` + self + "' | sudo tee " + file + " && sudo apparmor_parser -r " + file
	case setting("kernel/unprivileged_userns_clone") == "0":
		return no + "the system lets only root make user namespaces. " + allow("kernel.unprivileged_userns_clone", "1")
	case setting("user/max_user_namespaces") == "0":
		return no + "the system allows no user namespaces. " + allow("user.max_user_namespaces", "10000")
	}
	return no + "it can't make user namespaces (" + err.Error() + "). In a container, whoever started it decides that."
}
