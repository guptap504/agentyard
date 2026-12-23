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

// GitStatus is the agent's project's repo for the git pane: its branch,
// changes, and whether it may be changed now (not while the agent works).
func (s *Service) GitStatus(agent string) (control.GitStatus, error) {
	return s.b.GitStatus(s.ctx, agent)
}

// GitDiff is one file's change: staged (HEAD to the index) or not (the
// index to the file); orig is a staged rename's old path.
func (s *Service) GitDiff(agent, path, orig string, staged bool) (control.GitDiff, error) {
	return s.b.GitDiff(s.ctx, agent, path, orig, staged)
}

// GitDo is one of the git pane's writes (op: stage, unstage, discard,
// commit, switch, fetch, pull, push, unlock); it returns the repo after.
func (s *Service) GitDo(agent string, p control.GitDoParams) (control.GitStatus, error) {
	return s.b.GitDo(s.ctx, agent, p)
}
