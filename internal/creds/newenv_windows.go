package creds

import "golang.org/x/sys/windows/registry"

// StoredVariable is an environment variable as Windows stores it for new
// programs (setx, System Properties): the user's, else the machine's.
var StoredVariable = func(name string) (string, bool) {
	if v, ok := storedIn(registry.CURRENT_USER, `Environment`, name); ok {
		return v, true
	}
	return storedIn(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, name)
}

// storedIn reads the one value called name, not the others.
func storedIn(root registry.Key, path, name string) (string, bool) {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", false
	}
	defer k.Close()
	v, kind, err := k.GetStringValue(name)
	if err != nil {
		return "", false
	}
	if kind == registry.EXPAND_SZ {
		if x, err := registry.ExpandString(v); err == nil {
			v = x
		}
	}
	return v, true
}
