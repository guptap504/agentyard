package sys

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAt(t *testing.T) {
	const mb = 1 << 20
	base := map[string]string{
		"proc/meminfo":     "MemTotal:  3885056 kB\nMemFree:  100000 kB\nMemAvailable:  1740800 kB\nSwapTotal:  0 kB\nSwapFree:  0 kB\n", // 3794, 1700
		"proc/self/cgroup": "0::/user.slice/a.slice/b.scope\n",
	}
	for _, x := range []struct {
		name  string
		files map[string]string
		want  Memory
	}{
		{"the machine's", nil, Memory{Free: 1700 * mb, Total: 3794 * mb}},
		{"swap", map[string]string{"proc/meminfo": "MemTotal: 2097152 kB\nMemAvailable: 512000 kB\nSwapTotal: 1048576 kB\nSwapFree: 1024000 kB\n"}, Memory{Free: 1500 * mb, Total: 3072 * mb}},
		{"no limit in the cgroup", map[string]string{"cg/user.slice/a.slice/memory.max": "max\n", "cg/user.slice/a.slice/memory.current": "5\n"}, Memory{Free: 1700 * mb, Total: 3794 * mb}},
		{"a limit above its own", map[string]string{"cg/user.slice/a.slice/memory.max": "943718400\n", "cg/user.slice/a.slice/memory.current": "314572800\n",
			"cg/user.slice/a.slice/memory.stat": "anon 1\ninactive_file 104857600\n"}, Memory{Free: 700 * mb, Total: 900 * mb, Limited: true}},
		// On a server after two VMs: nothing runs, and nearly all is file cache.
		{"a limit filled with files read again and again", map[string]string{"cg/user.slice/memory.max": "1887436800\n", "cg/user.slice/memory.current": "1415577600\n",
			"cg/user.slice/memory.stat": "anon 52428800\nfile 1258291200\nfile_mapped 104857600\ninactive_file 524288000\nactive_file 734003200\nslab_reclaimable 104857600\n"}, Memory{Free: 1650 * mb, Total: 1800 * mb, Limited: true}},
		{"a limit that swap doesn't add to", map[string]string{"proc/meminfo": "MemTotal: 2097152 kB\nMemAvailable: 2048000 kB\nSwapTotal: 1048576 kB\nSwapFree: 1024000 kB\n",
			"cg/user.slice/memory.max": "943718400\n", "cg/user.slice/memory.current": "104857600\n", "cg/user.slice/memory.swap.max": "0\n"}, Memory{Free: 800 * mb, Total: 900 * mb, Limited: true}},
		{"a limit that leaves more than there is", map[string]string{"cg/user.slice/memory.max": "3221225472\n", "cg/user.slice/memory.current": "0\n"}, Memory{Free: 1700 * mb, Total: 3794 * mb}},
	} {
		dir := t.TempDir()
		for _, m := range []map[string]string{base, x.files} {
			for n, s := range m {
				os.MkdirAll(filepath.Dir(filepath.Join(dir, n)), 0o755)
				os.WriteFile(filepath.Join(dir, n), []byte(s), 0o644)
			}
		}
		if got, ok := memoryAt(filepath.Join(dir, "proc"), filepath.Join(dir, "cg")); !ok || got != x.want {
			t.Errorf("%s: %+v %v, want %+v", x.name, got, ok, x.want)
		}
	}
	if _, ok := memoryAt(t.TempDir(), t.TempDir()); ok {
		t.Error("it knows without a /proc")
	}
	if r, ok := MemoryNow(); ok != (runtime.GOOS == "linux" || runtime.GOOS == "windows") || ok && (r.Free <= 0 || r.Free > r.Total) {
		t.Errorf("here: %+v %v", r, ok)
	}
}
