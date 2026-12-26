// Package sys is what agentyard asks of the operating system where macOS,
// Linux and Windows differ, each thing in a file of its own:
//
//   - proc.go: starting programs, by one rule on whether a child may open
//     a window (Command, CommandContext, Hide), and children that end with
//     this process (StartTied).
//   - flock.go: a file's advisory exclusive lock (TryLock, Unlock).
//   - atomicfile.go: files replaced in one step, inside a directory a guest
//     can write too (WriteAtomic, WriteAtomicIn, ReadRegular, ReplaceFile),
//     and read past the moment they are replaced (ReadAtomic).
//   - npipe.go: Windows named pipes, where Rex listens there (DialPipe,
//     PipePath, IsPipe).
//   - console_windows.go: a Windows pseudo-console for a program
//     (StartConsole).
//   - memory.go: the memory programs can still have (MemoryNow,
//     NeedMemory).
package sys
