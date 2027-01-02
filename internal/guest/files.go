package guest

import "github.com/guptap504/agentyard/internal/wire"

// filesTools are files_reserve and files_release.
func filesTools() []toolDef {
	def := adminDef()
	paths := "Files and folders, by their path in the project's folder, such as internal/link/session.go. A folder is everything in it. In another copy of the project, such as a worktree, give the full path."
	return []toolDef{
		def(wire.MethodFilesReserve, "Reserve files",
			"Say which files you're about to change, where others work in the same folder: an agent and its subagents. They see it, and leave those alone until you're done. "+
				"If another has any of them, you get none, and are told who has it and for what: do something else first, or ask them with a2a_send_task; don't change it meanwhile. "+
				"Reserve just what you need, and give it back with files_release as soon as you're done; it's given back by itself once you've been idle for some minutes. "+
				"With no paths: who has what now. Where you work alone, you don't need it.",
			obj(map[string]any{"paths": arr(paths), "why": str("What you're doing to them, in a few words, for the others.")}), false, false),
		def(wire.MethodFilesRelease, "Give files back",
			"Give back files you reserved with files_reserve, so others may change them.",
			obj(map[string]any{"paths": arr("Which of them, as you reserved them. Default: all.")}), false, false),
	}
}
