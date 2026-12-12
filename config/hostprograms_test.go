package config

import (
	"errors"
	"slices"
	"testing"

	"github.com/igorrius/ganglion/pdf"
	"github.com/igorrius/ganglion/update"
)

func TestLackedProgramsAreTheOnesLookPathMisses(t *testing.T) {
	missing := map[string]bool{pdf.RenderProgram: true}
	look := func(name string) (string, error) {
		if missing[name] {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	got := lackedPrograms(look, hostPrograms)
	if want := []update.Lack{{Program: pdf.RenderProgram, For: "looking at PDF pages"}}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	if got := lackedPrograms(func(string) (string, error) { return "/x", nil }, hostPrograms); got != nil {
		t.Fatalf("nothing is missing: %v", got)
	}
}
