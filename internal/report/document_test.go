package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type lists struct {
	Less []string `json:"less"`
	More []string `json:"more"`
}

func document(less, more int) (*Document, *lists) {
	data := &lists{}
	for i := range less {
		data.Less = append(data.Less, fmt.Sprintf("less-%03d", i))
	}
	for i := range more {
		data.More = append(data.More, fmt.Sprintf("more-%03d", i))
	}
	return &Document{Schema: Schema, Data: data}, data
}

func TestEncodeFitsAnySize(t *testing.T) {
	complete, _ := document(40, 60)
	full, err := complete.Encode(1<<20, false)
	if err != nil {
		t.Fatal(err)
	}
	for size := 500; size <= len(full)+1; size++ {
		d, data := document(40, 60)
		data.Less = Limit(d, data.Less, 30, "less", "--max-items", "narrow")
		data.More = Limit(d, data.More, 100, "more", "--max-items", "narrow")
		AllowTrim(d, &data.Less, "less", "narrow")
		AllowTrim(d, &data.More, "more", "narrow")
		out, err := d.Encode(size, false)
		if err != nil {
			t.Fatalf("%d: %v", size, err)
		}
		var got struct {
			Data      lists
			Truncated []Truncation
		}
		if err := json.Unmarshal(out, &got); err != nil || len(out) > size {
			t.Fatalf("%d: %d bytes, %v", size, len(out), err)
		}
		kept := map[string]int{"less": len(got.Data.Less), "more": len(got.Data.More)}
		total := map[string]int{"less": 40, "more": 60}
		for _, entry := range got.Truncated {
			if entry.Kept != kept[entry.What] || entry.Total != total[entry.What] {
				t.Fatalf("%d: %+v, but kept %v", size, entry, kept)
			}
			delete(total, entry.What)
		}
		if n, whole := total["more"]; whole && n != kept["more"] {
			t.Fatalf("%d: more was cut without saying so", size)
		}
		if kept["less"] > 0 && kept["more"] < 60 {
			t.Fatalf("%d: cut the more important list first: %v", size, kept)
		}
	}
}

func TestEncodeGivesUp(t *testing.T) {
	d, _ := document(0, 1)
	_, err := d.Encode(10, false)
	if e, ok := errors.AsType[*Error](err); !ok || e.Code != CodeTooLarge {
		t.Errorf("got %v", err)
	}
}

func TestText(t *testing.T) {
	text, d := Text{Max: 3}, &Document{}
	for in, want := range map[string]string{"äöü": "äöü", "äöüx": "äöü…", "": ""} {
		if got := text.Cut(in); got != want {
			t.Errorf("%q: got %q", in, got)
		}
	}
	text.Report(d)
	if len(d.Truncated) != 1 || d.Truncated[0].Kept != 3 || d.Truncated[0].Total != 4 {
		t.Errorf("got %+v", d.Truncated)
	}
}

func TestMarshalKeepsPromQLReadable(t *testing.T) {
	out, err := Marshal("a > 1 && b < 2", false)
	if err != nil || strings.Contains(string(out), `\u`) {
		t.Errorf("got %s, %v", out, err)
	}
}

func TestExitCodes(t *testing.T) {
	for code, want := range map[Code]int{
		CodeInternal: 1, CodeUsage: 2, CodeAmbiguous: 2, CodeNotFound: 3, CodeAuth: 4, CodeUnreachable: 5, CodeTimeout: 5,
		CodeRejected: 7, CodeBadResponse: 7, CodeTooLarge: 7, "other": 1,
	} {
		if got := code.Exit(); got != want {
			t.Errorf("%s: got %d, want %d", code, got, want)
		}
	}
	if e := AsError(errors.New("x")); e.Code != CodeInternal {
		t.Errorf("got %+v", e)
	}
}
