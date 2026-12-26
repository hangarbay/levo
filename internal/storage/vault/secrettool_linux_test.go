//go:build linux

package vault

import (
	"errors"
	"strings"
	"testing"
)

func TestSecretToolVault_StoreLoadDelete(t *testing.T) {
	type call struct {
		stdin []byte
		args  []string
	}
	var calls []call
	v := NewSecretToolVault()
	v.runFn = func(stdin []byte, args ...string) ([]byte, error) {
		calls = append(calls, call{stdin: stdin, args: args})
		switch args[0] {
		case "store":
			return nil, nil
		case "lookup":
			if strings.HasSuffix(strings.Join(args, " "), "openai") {
				return []byte("sk-secret\n"), nil
			}
			return nil, ErrNotFound
		case "clear":
			return nil, nil
		}
		return nil, errors.New("unexpected")
	}

	h, err := v.Store("openai", "sk-secret")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || string(calls[0].stdin) != "sk-secret" {
		t.Fatalf("store call = %+v, want secret over stdin", calls)
	}
	for _, a := range calls[0].args {
		if strings.Contains(a, "sk-secret") {
			t.Fatalf("secret leaked into store argv: %v", calls[0].args)
		}
	}
	if got, err := v.Load(h); err != nil || got != "sk-secret" {
		t.Fatalf("Load = %q, %v", got, err)
	}
	if got, err := v.Load("st-x|missing"); !errors.Is(err, ErrNotFound) || got != "" {
		t.Fatalf("Load missing = %q, %v", got, err)
	}
	if got, err := v.Load("malformed"); !errors.Is(err, ErrNotFound) || got != "" {
		t.Fatalf("Load malformed = %q, %v", got, err)
	}
	if err := v.Delete("openai"); err != nil {
		t.Fatal(err)
	}
}
