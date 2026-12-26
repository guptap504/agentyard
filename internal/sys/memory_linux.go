package sys

func memoryNow() (Memory, bool) { return memoryAt("/proc", "/sys/fs/cgroup") }
