package front

import (
	"strings"
	"testing"
)

// "ask-web@far" asks web@far, though it has "ask-web" in it, in whichever
// order the peers were given.
func TestTheLongerPeerIsAsked(t *testing.T) {
	for _, peers := range [][]string{{"web", "web@far", "api"}, {"web@far", "api", "web"}} {
		for _, p := range peers {
			said := "please ask-" + p + " now"
			for _, turn := range script("claude", peers).Turns {
				if turn.Match != "" && strings.Contains(said, turn.Match) {
					if turn.Match != "ask-"+p {
						t.Errorf("peers %q: %q is answered by the turn for %q", peers, said, turn.Match)
					}
					break
				}
			}
		}
	}
}
