package handlers

import (
	"bytes"
	"regexp"
	"testing"
)

// The byte scan must match the regexp it replaced on every shape, including
// nested '<', unterminated '<', stray '>', and invalid UTF-8.
func TestOfficialStripTagsMatchesRegexp(t *testing.T) {
	re := regexp.MustCompile(`<[^>]*>`)
	for _, in := range []string{"", "plain", "<a>x</a>", "a<b<c>d", "a<b", "a>b<", "<>", "<<>>", "x<a href=\"y\">z", "\xff<\xfe>\xfd", "<a>\n<b\n>", "1<2 and 3>2"} {
		if got, want := officialStripTags(in), re.ReplaceAllString(in, " "); got != want {
			t.Fatalf("%q: got %q want %q", in, got, want)
		}
	}
}

// A changed byte must miss the memo and be re-validated, never served from a
// previous good parse of near-identical input.
func TestOfficialSemanticMemoMissesTamperedInput(t *testing.T) {
	good := []byte(`총 <strong>2</strong>건 <a data-nttNo="11"><strong class="tit">a</strong></a> <a data-nttNo="12"><strong class="tit">b</strong></a>`)
	first, err := officialSemantic(good, "nxt_list")
	if err != nil {
		t.Fatal(err)
	}
	first[0] ^= 0xff // caller mutation must not poison the memo
	again, err := officialSemantic(good, "nxt_list")
	if err != nil || again[0] == first[0] {
		t.Fatalf("memo returned shared/mutated bytes: %v", err)
	}
	tampered := bytes.Replace(good, []byte(`data-nttNo="12"`), []byte(`data-nttNo="11"`), 1)
	if _, err := officialSemantic(tampered, "nxt_list"); err == nil {
		t.Fatal("tampered (duplicate id) input must be re-validated and rejected, not served from the memo")
	}
	if _, err := officialSemantic(good, "nxt_list"); err != nil {
		t.Fatal(err)
	}
}

func TestOfficialCopyAndEqualKeepWireSemantics(t *testing.T) {
	src := officialObject{"a": []any{"x", 1.5, nil, officialObject{"k": true}}, "n": nil, "i": 7, "s": []string{"p"}}
	c := oc(src)
	if !bytes.Equal(oj(c), oj(src)) {
		t.Fatalf("copy wire differs: %s vs %s", oj(c), oj(src))
	}
	if _, isFloat := c["i"].(float64); !isFloat {
		t.Fatalf("int must normalize to float64 like the JSON round trip, got %T", c["i"])
	}
	c["a"].([]any)[0] = "mutated"
	if src["a"].([]any)[0] != "x" {
		t.Fatal("copy must not alias the source")
	}
	if !oe(officialObject{"k": "a\xff"}, officialObject{"k": "a\xfe"}) {
		t.Fatal("invalid UTF-8 values that encode alike must still compare equal")
	}
	if oe(officialObject{"k": "a"}, officialObject{"k": "b"}) || oe([]any{1.0}, []any{1.0, 2.0}) {
		t.Fatal("different values must compare unequal")
	}
}
