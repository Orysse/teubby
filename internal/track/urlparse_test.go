package track

import (
	"strings"
	"testing"
)

const id = "dQw4w9WgXcQ"

func TestParseAccepted(t *testing.T) {
	for raw, want := range map[string]Ref{
		"https://youtu.be/" + id + "?t=30":                            {"yt", id, "https://www.youtube.com/watch?v=" + id},
		"https://youtu.be/" + id + "/":                                {"yt", id, "https://www.youtube.com/watch?v=" + id},
		"https://m.youtube.com/watch?v=" + id + "&list=RDdQw4w9WgXcQ": {"yt", id, "https://www.youtube.com/watch?v=" + id},
		"https://www.youtube.com/watch?v=" + id + "&v=aaaaaaaaaaa":    {"yt", id, "https://www.youtube.com/watch?v=" + id},
		"https://music.youtube.com/watch?v=" + id:                     {"yt", id, "https://www.youtube.com/watch?v=" + id},
		"https://YouTube.com./shorts/" + id + "/":                     {"yt", id, "https://www.youtube.com/watch?v=" + id},
		"https://www.youtube.com/embed/" + id + "#frag":               {"yt", id, "https://www.youtube.com/watch?v=" + id},
		"https://www.youtube.com/watch?v=-execABCDEF":                 {"yt", "-execABCDEF", "https://www.youtube.com/watch?v=-execABCDEF"},
		"https://soundcloud.com/Artiste/Titre?si=x":                   {"sc", "artiste/titre", "https://soundcloud.com/artiste/titre"},
		"https://m.soundcloud.com/some-artist/some_track/":            {"sc", "some-artist/some_track", "https://soundcloud.com/some-artist/some_track"},
	} {
		got, err := Parse(raw)
		if err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
}

func TestParseRejected(t *testing.T) {
	for _, raw := range []string{
		"http://www.youtube.com/watch?v=" + id,
		"https://evil.com/youtube.com/watch?v=" + id,
		"https://youtube.com.evil.com/watch?v=" + id,
		"https://user@youtube.com/watch?v=" + id,
		"https://youtube.com:8443/watch?v=" + id,
		"file:///etc/passwd",
		"https://www.youtube.com/watch?v=dQw4w9WgXc",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQQ",
		"https://youtu.be/dQw4w9WgXc",
		"https://www.youtube.com/watch",
		"https://www.youtube.com/playlist?list=PL123",
		"https://soundcloud.com/a/sets/b",
		"https://soundcloud.com/a/sets",
		"https://soundcloud.com/a/spotlight",
		"https://soundcloud.com/a/comments",
		"https://soundcloud.com/a",
		"https://on.soundcloud.com/x",
		"https://soundcloud.com/a%2Fb/c",
		"https://youtu.be/" + id + "%2F",
		"https://www.youtube.com/shorts/a%5Cb",
		"https://www.youtube.com/watch?v=" + id + "\n",
		"https://www.youtube.com/watch?v=" + id + "&x=" + strings.Repeat("a", 2048),
		"javascript:alert(1)",
		"",
	} {
		if got, err := Parse(raw); err == nil {
			t.Errorf("Parse(%q) accepted: %+v", raw, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"https://youtu.be/" + id, "https://soundcloud.com/a/b", "https://www.youtube.com/watch?v=" + id + "&v=x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		ref, err := Parse(raw)
		if err != nil {
			return
		}
		if !strings.HasPrefix(ref.CanonicalURL, "https://www.youtube.com/watch?v=") && !strings.HasPrefix(ref.CanonicalURL, "https://soundcloud.com/") {
			t.Fatalf("bad canonical url %q", ref.CanonicalURL)
		}
		again, err := Parse(ref.CanonicalURL)
		if err != nil || again != ref {
			t.Fatalf("not stable: %+v -> %+v, %v", ref, again, err)
		}
	})
}

func TestParseKey(t *testing.T) {
	for key, ok := range map[string]bool{
		"yt:" + id: true, "sc:123": true, "nd:2kU5YVK0cM1xgD6Ckzu1Xb": true, "nd:a_b-c": true,
		"yt:short": false, "sc:abc": false, "nd:../x": false, "nd:a/b": false, "nd:" + strings.Repeat("a", 65): false,
		"nd:": false, "xx:1": false, id: false, "nd:a b": false, "nd:a?x=1": false,
	} {
		if _, _, err := ParseKey(key); (err == nil) != ok {
			t.Errorf("ParseKey(%q) = %v, want ok=%v", key, err, ok)
		}
	}
}
