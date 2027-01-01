package luaharness

import (
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"

	rt "github.com/arnodel/golua/runtime"
)

// tokenLib is how tokens are made and read, and what goes with a login.
func (x *instance) tokenLib(lib addLib, str giveText) {
	lib("jwt", map[string]func([]rt.Value) ([]rt.Value, error){
		// read gives a JWT's claims that fit the shape, and the error there was.
		// They're only read: nobody has checked its signature.
		"read": func(args []rt.Value) ([]rt.Value, error) {
			b, s, err := x.readable(arg(args, 0))
			if err != nil {
				return nil, err
			}
			sh, err := x.shapeArg(arg(args, 1))
			if err != nil {
				return nil, err
			}
			if s != nil {
				if err := sh.guard(); err != nil {
					return nil, err
				}
			}
			x.vm.R.RequireBytes(len(b))
			bad := []rt.Value{rt.NilValue, x.hold(&failure{errors.New("not a JWT")})}
			parts := strings.Split(string(b), ".")
			if len(parts) < 2 {
				return bad, nil
			}
			claims, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
			if err != nil {
				return bad, nil
			}
			v, err := x.read(sh, claims, s)
			if err != nil {
				return []rt.Value{v, x.hold(&failure{err})}, nil
			}
			return []rt.Value{v}, nil
		},
	})
	lib("base64", map[string]func([]rt.Value) ([]rt.Value, error){
		// url writes a text as the base64 of tokens and addresses, which has no
		// padding.
		"url": func(args []rt.Value) ([]rt.Value, error) {
			s, ok := arg(args, 0).TryString()
			if !ok {
				return nil, errText
			}
			return str(base64.RawURLEncoding.EncodeToString([]byte(s))), nil
		},
	})
	lib("path", map[string]func([]rt.Value) ([]rt.Value, error){
		// abs is a path from the root, without its "." and "..".
		"abs": func(args []rt.Value) ([]rt.Value, error) {
			p, ok := arg(args, 0).TryString()
			if !ok {
				return nil, errors.New("it takes a path")
			}
			if a, err := filepath.Abs(p); err == nil {
				p = a
			}
			return str(p), nil
		},
	})
}

// placeholder reports whether a text is what agentyard gives an agent for a
// login: smolvm's, or the swap proxy's, which has no "." as a JWT has. That's
// one question, which the script can't change.
func placeholder(s *sealed) ([]rt.Value, error) {
	if s.made {
		return nil, errMade
	}
	t := string(s.b)
	return []rt.Value{rt.BoolValue(strings.HasPrefix(t, "SMOL_PLACEHOLDER_") || strings.Contains(t, "smph") && !strings.Contains(t, "."))}, nil
}
