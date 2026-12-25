//go:build !darwin && !windows

package matrix

const systemPath = "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

func systemEnv(e map[string]string, home string) {
	// No session bus: a harness would ask it for the user's keyring.
	e["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=/dev/null"
	e["XDG_RUNTIME_DIR"] = home + "/.run"
}

func (w *world) fence(argv []string) []string { return argv }
