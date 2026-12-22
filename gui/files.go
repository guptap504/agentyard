package main

// The editor tab: a project's files, through the daemon (ui.Backend's
// File* calls), never read here, so a project on a linked machine opens
// the same way, over the daemon's link. Paths are relative to the
// project's folder, with forward slashes on every OS; the daemon keeps
// them inside it.

import "github.com/guptap504/agentyard/internal/control"

// FileList lists a folder of the agent's project ("" = the folder itself).
func (s *Service) FileList(agent, path string) (control.FileList, error) {
	return s.b.FileList(s.ctx, agent, path)
}

// FileRead reads a text file of the agent's project (up to 2 MB, no NUL
// bytes, UTF-8).
func (s *Service) FileRead(agent, path string) (control.FileContent, error) {
	return s.b.FileRead(s.ctx, agent, path)
}

// FileWrite saves a file of the agent's project. With base (its stat when
// it was read), a file that changed on disk since isn't written: the
// answer says conflict, with the file's stat now.
func (s *Service) FileWrite(agent, path, content string, base *control.FileStat) (control.FileWritten, error) {
	return s.b.FileWrite(s.ctx, agent, path, content, base)
}

// FileStat is a file's size and mtime, for watching it.
func (s *Service) FileStat(agent, path string) (control.FileStat, error) {
	return s.b.FileStat(s.ctx, agent, path)
}
