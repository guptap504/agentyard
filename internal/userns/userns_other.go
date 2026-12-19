//go:build !linux

package userns

import (
	"context"
	"errors"
	"io/fs"
)

var errLinux = errors.New("rootless Docker sharing is Linux only")

func getACL(string, string) ([]entry, error)  { return nil, errLinux }
func setACL(string, string, []entry) error    { return errLinux }
func statOwner(fs.FileInfo) (uint32, bool)    { return 0, false }
func statIDs(fs.FileInfo) (int, int, bool)    { return 0, 0, false }
func EnginePID() (int, error)                 { return 0, errLinux }
func AgentHostUID() (int, error)              { return -1, errLinux }
func Reclaim(context.Context, []string) error { return errLinux }
