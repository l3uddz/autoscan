package autoscan

import (
	"regexp"
	"slices"
	"testing"

	"pgregory.net/rapid"
)

// TestRapidRewriteKeepsFirstMatchAndCaptures verifies NewRewriter applies the first matching rule with capture
// substitution and leaves non-matching siblings unchanged.
func TestRapidRewriteKeepsFirstMatchAndCaptures(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		root := rapid.SampledFrom([]string{"TV+", "shows (4K)", "日本語", "Movies.1"}).Draw(t, "root")
		folder := rapid.StringMatching(`[a-zA-Z0-9 $&._é]{1,16}`).Draw(t, "folder")
		mounts := rapid.Permutation([]string{"first", "second", "third"}).Draw(t, "mounts")
		rules := []Rewrite{{From: "^/unrelated/", To: "/ignored/"}}
		for _, mount := range mounts {
			rules = append(rules, Rewrite{From: "^/" + regexp.QuoteMeta(root) + "/(.+)$", To: "/" + mount + "/$1"})
		}
		rewrite, err := NewRewriter(rules)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := rewrite("/"+root+"/"+folder), "/"+mounts[0]+"/"+folder; got != want {
			t.Fatalf("rewrote to %q, want %q", got, want)
		}
		other := "/" + root + "2/" + folder
		if got := rewrite(other); got != other {
			t.Fatalf("rewrote sibling %q to %q", other, got)
		}
	})
}

// TestRapidFilterExclusionsWin verifies exclude patterns always override include patterns across generated rule
// combinations.
func TestRapidFilterExclusionsWin(t *testing.T) {
	kinds := rapid.SampledFrom([]string{"tv", "film", "music", "extras"})
	patterns := func(names []string) []string {
		var rules []string
		for _, name := range names {
			rules = append(rules, "^/"+name+"/")
		}
		return rules
	}
	rapid.Check(t, func(t *rapid.T) {
		included := rapid.SliceOfN(kinds, 0, 6).Draw(t, "included")
		excluded := rapid.SliceOfN(kinds, 0, 6).Draw(t, "excluded")
		allows, err := NewFilterer(patterns(included), patterns(excluded))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"tv", "film", "music", "extras", "tv2"} {
			want := !slices.Contains(excluded, name) && (len(included) == 0 || slices.Contains(included, name))
			if got := allows("/" + name + "/film.mkv"); got != want {
				t.Fatalf("filter for %q = %v, want %v", name, got, want)
			}
		}
	})
}
