package eventadmin

import (
	"errors"
	"testing"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

func errCode(err error) string {
	var apiErr *httpx.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return ""
}

func TestDecideCategoryEdit(t *testing.T) {
	empty := CategoryState{ParticipationType: "duet", Fee: 100}
	entered := CategoryState{ParticipationType: "duet", Fee: 100, ActiveEntries: 2, AnyEntries: 2}
	cases := []struct {
		name string
		cur  CategoryState
		next CategoryEdit
		code string
	}{
		{"duet to solo before entries (gap #2)", empty, CategoryEdit{"solo", 100}, ""},
		{"fee change before entries (A3)", empty, CategoryEdit{"duet", 150}, ""},
		{"fee change after entries", entered, CategoryEdit{"duet", 150}, ""},
		{"type change after entries", entered, CategoryEdit{"solo", 100}, "category_in_use"},
		{"type change once only history remains", CategoryState{ParticipationType: "duet", AnyEntries: 3}, CategoryEdit{"group", 100}, ""},
		{"unknown type", empty, CategoryEdit{"trio", 100}, "bad_request"},
		{"negative fee", empty, CategoryEdit{"duet", -1}, "bad_request"},
	}
	for _, c := range cases {
		if got := errCode(DecideCategoryEdit(c.cur, c.next)); got != c.code {
			t.Errorf("%s: code %q, want %q", c.name, got, c.code)
		}
	}
	if errCode(DecideCategoryRemoval(CategoryState{AnyEntries: 1})) != "category_in_use" || DecideCategoryRemoval(CategoryState{}) != nil {
		t.Error("removal rule")
	}
}
