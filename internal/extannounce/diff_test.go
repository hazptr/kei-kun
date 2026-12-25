package extannounce

import (
	"reflect"
	"testing"

	"github.com/hazptr/kei-kun/internal/extindex"
)

// TestDecodeStoredRow reads a row as it was written: a sent post's list opens for 30 days, so the format stays.
func TestDecodeStoredRow(t *testing.T) {
	t.Parallel()
	const row = `{"changes":[` +
		`{"kind":"updated","old":{"pkg":"a.one","name":"One","code":1,"version":"1.1","langs":["en"],"content":"safe","apk":"https://a.example/1.apk"},` +
		`"new":{"pkg":"a.one","name":"One","code":2,"version":"1.2","langs":["en","es"],"content":"nsfw"},"downgrade":true},` +
		`{"kind":"added","new":{"pkg":"a.two","name":"Two","code":3,"version":"1.3","content":"safe"}}],` +
		`"omitted":{"removed":4},"listed":12}`
	got, err := decodeDiff([]byte(row))
	if err != nil {
		t.Fatal(err)
	}
	want := newPublish([]extindex.Change{
		{
			Kind: extindex.Updated, Downgrade: true,
			Old: extindex.Package{
				Pkg: "a.one", Name: "One", Code: 1, Version: "1.1", Langs: []string{"en"}, Content: extindex.ContentSafe, APK: "https://a.example/1.apk",
			},
			New: extindex.Package{Pkg: "a.one", Name: "One", Code: 2, Version: "1.2", Langs: []string{"en", "es"}, Content: extindex.ContentNSFW},
		},
		{Kind: extindex.Added, New: extindex.Package{Pkg: "a.two", Name: "Two", Code: 3, Version: "1.3", Content: extindex.ContentSafe}},
	}, map[extindex.ChangeKind]int{extindex.Removed: 4}, 12)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if empty, err := decodeDiff([]byte(`{}`)); err != nil || len(empty.changes) != 0 {
		t.Errorf("an emptied row = %+v, %v", empty, err)
	}
}
