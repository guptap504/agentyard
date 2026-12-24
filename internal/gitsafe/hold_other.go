//go:build !windows

package gitsafe

import (
	"context"
	"io"
)

func keep(context.Context, string, string, bool) (io.Closer, error) { return nil, errCantKeep }
