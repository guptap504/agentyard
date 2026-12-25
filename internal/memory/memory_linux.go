package memory

func now() (Room, bool) { return at("/proc", "/sys/fs/cgroup") }
