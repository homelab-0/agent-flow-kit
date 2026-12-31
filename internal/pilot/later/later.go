// Package later has regular expressions that are compiled when they are first used.
// Every start of afk would pay for them otherwise, also "afk version". A file of Pilot
// imports it in place of regexp, under that name, so none of its patterns can be
// forgotten.
package later

import (
	"io"
	"regexp"
	"sync"
)

var patterns []*Regexp

// Regexp stands for a regexp.Regexp, with the methods that Pilot needs.
type Regexp struct{ built func() *regexp.Regexp }

// MustCompile is regexp.MustCompile, but a bad pattern panics at its first use or in
// Warm. Only package variables may call it.
func MustCompile(pattern string) *Regexp {
	r := &Regexp{sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(pattern) })}
	patterns = append(patterns, r) // package variables are set one at a time
	return r
}

// Warm compiles all patterns, so that nothing a person says has to wait for one.
func Warm() {
	for _, r := range patterns {
		r.built()
	}
}

func (r *Regexp) MatchString(s string) bool              { return r.built().MatchString(s) }
func (r *Regexp) FindString(s string) string             { return r.built().FindString(s) }
func (r *Regexp) FindStringIndex(s string) []int         { return r.built().FindStringIndex(s) }
func (r *Regexp) FindStringSubmatch(s string) []string   { return r.built().FindStringSubmatch(s) }
func (r *Regexp) FindStringSubmatchIndex(s string) []int { return r.built().FindStringSubmatchIndex(s) }
func (r *Regexp) FindAllString(s string, n int) []string { return r.built().FindAllString(s, n) }
func (r *Regexp) FindAllStringIndex(s string, n int) [][]int {
	return r.built().FindAllStringIndex(s, n)
}
func (r *Regexp) FindAllStringSubmatchIndex(s string, n int) [][]int {
	return r.built().FindAllStringSubmatchIndex(s, n)
}
func (r *Regexp) ReplaceAllString(s, with string) string { return r.built().ReplaceAllString(s, with) }
func (r *Regexp) ReplaceAllStringFunc(s string, with func(string) string) string {
	return r.built().ReplaceAllStringFunc(s, with)
}
func (r *Regexp) Split(s string, n int) []string           { return r.built().Split(s, n) }
func (r *Regexp) FindReaderIndex(from io.RuneReader) []int { return r.built().FindReaderIndex(from) }
func (r *Regexp) String() string                           { return r.built().String() }
