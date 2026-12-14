package benchtrial

import (
	"context"
	"errors"
	"testing"
)

func TestExactGradeAndHistory(t *testing.T) {
	answers := []string{"[0,1,2,4,4,5]", "[0,0,1,0,0,0,1,1,0]", "[0,5,2,6,10,-1,-1]", "[2,6,0,4,4,6]", "[4,11,7,4,12]"}
	ask := func(context.Context, string) (string, error) { a := answers[0]; answers = answers[1:]; return a, nil }
	r, err := Run(t.Context(), "example", "local", ask, nil)
	if err != nil || r.Passed != 5 {
		t.Fatal(r, err)
	}
	dir := t.TempDir()
	if err := Save(dir, "one", r); err != nil {
		t.Fatal(err)
	}
	if Latest(dir, "example", "local", "two") != nil || Latest(dir, "example", "free", "one") != nil || Latest(dir, "example", "local", "one") == nil {
		t.Fatal("wrong target")
	}
	answers = []string{"[null,1,2,4,4,5]", "[1]", "[0,5,2,6,10,-1,-1] and more", "[2,6,null,4,4,6]", "null"}
	r, err = Run(t.Context(), "example", "local", ask, nil)
	if err != nil || r.Passed != 0 {
		t.Fatal(r, err)
	}
	n := 0
	r, err = Run(t.Context(), "example", "local", func(context.Context, string) (string, error) {
		n++
		if n == 2 {
			return "", errors.New("unavailable")
		}
		return "[]", nil
	}, nil)
	if err == nil || n != 2 || Save(dir, "one", r) == nil || Latest(dir, "example", "local", "one").Passed != 5 {
		t.Fatal("partial result replaced last complete suite")
	}
}
