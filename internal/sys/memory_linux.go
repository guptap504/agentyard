package sys

func memoryNow() (Memory, bool) { return memoryAt("/proc", "/sys/fs/cgroup") }

// MemoryShort is for a Mac: MemoryNow tells here.
func MemoryShort() bool { return false }
