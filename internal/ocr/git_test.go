package ocr

import "testing"

func TestNormalizeRepoURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"/git/nebula.git", "file:///git/nebula.git"},
		{"./local/repo", "file://./local/repo"},
		{"https://github.com/o/r.git", "https://github.com/o/r.git"},
		{"git@github.com:o/r.git", "git@github.com:o/r.git"},
		{"file:///already/prefixed", "file:///already/prefixed"},
		{"ssh://git@host/o/r.git", "ssh://git@host/o/r.git"},
	}
	for _, c := range cases {
		if got := normalizeRepoURL(c.in); got != c.want {
			t.Fatalf("normalizeRepoURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
