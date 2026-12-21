package swapproxy

import (
	"bytes"
	"io"
	"net/http"
	"strings"
)

// Responses to a swapped request are scrubbed: should the upstream echo
// the secret back (an error that quotes the header, a debug endpoint), the
// agent sees its placeholder instead. Headers and the body, streamed.

type scrubKey struct{}

func scrubResponse(res *http.Response) error {
	pairs, _ := res.Request.Context().Value(scrubKey{}).([][2]string)
	if len(pairs) == 0 {
		return nil
	}
	for _, vs := range res.Header {
		for i, v := range vs {
			vs[i] = scrubString(v, pairs)
		}
	}
	if res.StatusCode == http.StatusSwitchingProtocols {
		return nil // the body is the socket itself
	}
	if res.Header.Get("Content-Encoding") != "" {
		// Still encoded (an encoding the transport doesn't undo): what can't
		// be read can't be scrubbed, so it isn't passed on.
		res.Body.Close()
		res.Body = io.NopCloser(strings.NewReader("agentyard: refused a response to a credentialed request that it couldn't scan (Content-Encoding " + res.Header.Get("Content-Encoding") + ")"))
		res.StatusCode, res.Status = http.StatusBadGateway, "502 Bad Gateway"
		res.Header = http.Header{"Content-Type": {"text/plain"}}
		res.ContentLength = -1
		return nil
	}
	res.Body = &scrubber{r: res.Body, pairs: pairs}
	res.ContentLength = -1 // a placeholder needn't be the secret's length
	res.Header.Del("Content-Length")
	return nil
}

func scrubString(s string, pairs [][2]string) string {
	for _, p := range pairs {
		if p[0] != "" {
			s = strings.ReplaceAll(s, p[0], p[1])
		}
	}
	return s
}

// scrubber replaces each secret in a stream. It holds back only a tail
// that could be the start of a secret split across reads, so a streamed
// response (SSE) isn't delayed otherwise.
type scrubber struct {
	r     io.ReadCloser
	pairs [][2]string
	held  []byte // read, not yet passed on
	out   []byte // scrubbed, ready
	eof   bool
}

func (s *scrubber) Read(p []byte) (int, error) {
	for len(s.out) == 0 {
		if s.eof {
			if len(s.held) > 0 {
				s.out, s.held = s.scrub(s.held), nil
				continue
			}
			return 0, io.EOF
		}
		buf := make([]byte, 32*1024)
		n, err := s.r.Read(buf)
		s.held = append(s.held, buf[:n]...)
		if err == io.EOF {
			s.eof = true
		} else if err != nil {
			return 0, err
		}
		done := s.scrub(s.held)
		keep := s.partial(done)
		s.out, s.held = done[:len(done)-keep], append([]byte(nil), done[len(done)-keep:]...)
	}
	n := copy(p, s.out)
	s.out = s.out[n:]
	return n, nil
}

func (s *scrubber) scrub(b []byte) []byte {
	for _, p := range s.pairs {
		if p[0] != "" {
			b = bytes.ReplaceAll(b, []byte(p[0]), []byte(p[1]))
		}
	}
	return b
}

// partial is the length of b's longest tail that is a proper prefix of a
// secret: it may complete with the next read.
func (s *scrubber) partial(b []byte) int {
	best := 0
	for _, p := range s.pairs {
		sec := p[0]
		for n := min(len(sec)-1, len(b)); n > best; n-- {
			if bytes.HasSuffix(b, []byte(sec[:n])) {
				best = n
				break
			}
		}
	}
	return best
}

func (s *scrubber) Close() error { return s.r.Close() }
