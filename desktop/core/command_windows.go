package core

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/guptap504/agentyard/internal/store"
)

// addUserPath adds the folder of an installed app's exe to the user's own
// PATH, as the setup does at a first install.
func addUserPath(exe string) error {
	if _, ok := store.Current(); ok { // Windows did, with an alias
		if store.AliasOn() {
			return nil
		}
		return errors.New("Windows has it turned off: turn on agentyard.exe in Settings > Apps > Advanced app settings > App execution aliases")
	}
	if !strings.HasSuffix(strings.ToLower(exe), `\agentyard\app\agentyard.exe`) {
		return errors.New("this app isn't installed: run its setup first")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	added, err := addToPath(k, filepath.Dir(exe))
	if added && err == nil {
		// Explorer starts the next terminals with it.
		name, _ := windows.UTF16PtrFromString("Environment")
		const broadcast, settingChange, abortIfHung = 0xffff, 0x1a, 2
		_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW").
			Call(broadcast, settingChange, 0, uintptr(unsafe.Pointer(name)), abortIfHung, 2000, 0)
	}
	return err
}

// addToPath puts dir at the end of k's Path unless it's in it, and leaves
// the rest as it's stored: its %VARS%, and its kind.
func addToPath(k registry.Key, dir string) (added bool, err error) {
	old, kind, err := k.GetStringValue("Path")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return false, err
	}
	if slices.ContainsFunc(strings.Split(old, ";"), func(p string) bool {
		if full, err := registry.ExpandString(p); err == nil && p != "" {
			p = full
		}
		return strings.EqualFold(strings.TrimRight(p, `\`), strings.TrimRight(dir, `\`))
	}) {
		return false, nil
	}
	val := dir
	if old = strings.TrimRight(old, ";"); old != "" {
		val = old + ";" + dir
	}
	if kind == registry.SZ {
		return true, k.SetStringValue("Path", val)
	}
	return true, k.SetExpandStringValue("Path", val)
}
