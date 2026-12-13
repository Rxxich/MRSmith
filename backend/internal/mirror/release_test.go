package mirror

import "testing"

func TestStableName(t *testing.T) {
	for _, c := range []struct{ name, tag, want string }{
		{"tool-core-linux-amd64-v1.19.34-r4.gz", "v1.19.34-r4", "tool-core-linux-amd64.gz"},
		{"App_1.2.3_x64.exe", "v1.2.3", "App_x64.exe"},
		{"app-1.2.3.tar.gz", "1.2.3", "app.tar.gz"},
		{"v1.2.3-app.zip", "v1.2.3", "app.zip"},
		{"App-windows-amd64-setup.exe", "v0.5.12", "App-windows-amd64-setup.exe"},
		// Not a part of a longer version or word.
		{"app-1.2.10.zip", "v1.2", "app-1.2.10.zip"},
		{"app-v12.3.zip", "v2.3", "app-v12.3.zip"},
		// Nothing but the version is left as it is.
		{"1.2.3.zip", "v1.2.3", "1.2.3.zip"},
		{"checksums.txt", "v1.0.0", "checksums.txt"},
		// A one-character tag is too short to strip safely.
		{"app-1-linux.gz", "1", "app-1-linux.gz"},
	} {
		if got := stableName(c.name, c.tag); got != c.want {
			t.Errorf("stableName(%q, %q) = %q, want %q", c.name, c.tag, got, c.want)
		}
	}
}

func TestReleaseLink(t *testing.T) {
	for _, c := range []struct {
		link, owner, repo, tag string
		ok                     bool
	}{
		{"https://github.com/some-owner/Some-Tool/releases", "some-owner", "Some-Tool", "", true},
		{"https://github.com/o/r", "o", "r", "", true},
		{"https://github.com/o/r.git", "o", "r", "", true},
		{"https://github.com/o/r/releases/latest", "o", "r", "", true},
		{"https://github.com/o/r/releases/tag/v1.2%2Bb", "o", "r", "v1.2+b", true},
		{"https://github.com/o/r/releases/latest/download/app.exe", "", "", "", false},
		{"https://github.com/o/r/releases/download/v1/app.exe", "", "", "", false},
		{"https://github.com/o/r/blob/main/README.md", "", "", "", false},
		{"https://example.com/o/r/releases", "", "", "", false},
	} {
		owner, repo, tag, ok := ReleaseLink(c.link)
		if ok != c.ok || owner != c.owner || repo != c.repo || tag != c.tag {
			t.Errorf("ReleaseLink(%q) = %q %q %q %v", c.link, owner, repo, tag, ok)
		}
	}
}
