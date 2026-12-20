package testpath

import "testing"

func TestWindowsForms(t *testing.T) {
	if !Windows {
		if Abs("/a") != "/a" || Unix(`x\y`) != `x\y` || UnixUnder(`$HOME\x`, "$HOME") != `$HOME\x` {
			t.Error("only Windows changes anything")
		}
		return
	}
	for _, c := range [][2]string{
		{Unix(`--expose-socket /r/s.sock:C:\sm\w.sock --cd 'C:\Users\RUNNER~1\T' --from 'C:\sm\t\x.smolmachine' -v 'C:\sm\s\web:/state' -e 'GIT_AUTHOR_NAME=a (b)' --expose-socket '/root/s.sock:\sm\rex\web.sock'`),
			`--expose-socket /r/s.sock:/sm/w.sock --cd /Users/RUNNER~1/T --from /sm/t/x.smolmachine -v /sm/s/web:/state -e 'GIT_AUTHOR_NAME=a (b)' --expose-socket /root/s.sock:/sm/rex/web.sock`},
		{UnixUnder(`--secret-file 'K=$HOME\s\t' --smolfile '$HOME\.ay\Smolfile' "desc":"a\tb\nc","p":"$HOME\\code\\x","sh":"mkdir \"$HOME\""`, "$HOME"),
			`--secret-file K=$HOME/s/t --smolfile $HOME/.ay/Smolfile "desc":"a\tb\nc","p":"$HOME/code/x","sh":"mkdir \"$HOME\""`},
		{Abs("/home/me"), `C:\home\me`},
	} {
		if c[0] != c[1] {
			t.Errorf("got  %s\nwant %s", c[0], c[1])
		}
	}
}
