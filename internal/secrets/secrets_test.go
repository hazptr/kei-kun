package secrets_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"

	"github.com/hazptr/kei-kun/internal/secrets"
	"github.com/hazptr/kei-kun/internal/testdb"
)

const text = "canary-text"

func newStore(t *testing.T, guild uint64, secret string) *secrets.Store {
	t.Helper()
	s, err := secrets.New(guildID(guild), secret)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStore(t *testing.T) {
	t.Parallel()
	pool, ctx := testdb.Pool(t), t.Context()
	s := newStore(t, 1, "one")
	if _, err := s.Get(ctx, pool, "github.a"); !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	for _, v := range []string{text, text, "other"} { // replaces
		if err := s.Put(ctx, pool, "github.a", secrets.NewValue(v), 7); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Get(ctx, pool, "github.a"); err != nil || got.Reveal() != v {
			t.Fatalf("got %v", err)
		}
	}
	if err := s.Put(ctx, pool, "GitHub", secrets.NewValue(text), 7); err == nil {
		t.Error("a name without its module passes")
	}

	// Another key, name or server can't open the row; none of the errors holds the text.
	if _, err := newStore(t, 1, "two").Get(ctx, pool, "github.a"); !errors.Is(err, secrets.ErrOtherKey) {
		t.Errorf("another key: %v", err)
	}
	for _, move := range []string{
		`INSERT INTO secrets SELECT guild_id, 'github.b', key_id, nonce, ciphertext, set_by, set_at FROM secrets WHERE name = 'github.a' AND guild_id = 1`,
		`INSERT INTO secrets SELECT 2, name, key_id, nonce, ciphertext, set_by, set_at FROM secrets WHERE name = 'github.a' AND guild_id = 1`,
	} {
		if _, err := pool.Exec(ctx, move); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get(ctx, pool, "github.b"); !errors.Is(err, secrets.ErrDamaged) {
		t.Errorf("moved to another name: %v", err)
	}
	if _, err := newStore(t, 2, "one").Get(ctx, pool, "github.a"); !errors.Is(err, secrets.ErrDamaged) {
		t.Errorf("moved to another server: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE secrets SET ciphertext = set_byte(ciphertext, 0, get_byte(ciphertext, 0) # 1) WHERE guild_id = 1 AND name = 'github.a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, pool, "github.a"); !errors.Is(err, secrets.ErrDamaged) {
		t.Errorf("changed: %v", err)
	}
	for range 2 {
		if err := s.Delete(ctx, pool, "github.a"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get(ctx, pool, "github.a"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("deleted: %v", err)
	}
	if _, err := secrets.New(guildID(1), ""); err == nil {
		t.Error("no secret to derive a key from passes")
	}
}

// TestNonces: the same text is sealed differently each time.
func TestNonces(t *testing.T) {
	t.Parallel()
	pool, ctx := testdb.Pool(t), t.Context()
	s := newStore(t, 1, "one")
	seen := map[string]bool{}
	for range 5 {
		if err := s.Put(ctx, pool, "github.a", secrets.NewValue(text), 7); err != nil {
			t.Fatal(err)
		}
		var row string
		if err := pool.QueryRow(ctx, "SELECT nonce::text || ciphertext::text FROM secrets").Scan(&row); err != nil {
			t.Fatal(err)
		}
		if seen[row] || strings.Contains(row, fmt.Sprintf("%x", text)) {
			t.Fatal("sealed the same way twice, or not at all")
		}
		seen[row] = true
	}
}

// TestValueHides: no way of printing a Value, alone or inside something, shows its text.
func TestValueHides(t *testing.T) {
	t.Parallel()
	v := secrets.NewValue(text)
	type inner struct{ V secrets.Value }
	type outer struct {
		inner
		P *secrets.Value
		M map[string]secrets.Value
		u secrets.Value
	}
	o := outer{inner{v}, &v, map[string]secrets.Value{"k": v}, v}
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d", "%T"} {
		fmt.Fprintf(&out, verb+verb+verb, v, &v, o)
	}
	fmt.Fprint(&out, fmt.Errorf("wrapped: %v", v), v.String(), v.GoString())
	for _, h := range []slog.Handler{slog.NewJSONHandler(&out, nil), slog.NewTextHandler(&out, nil)} {
		slog.New(h).Info("m", slog.Any("v", v), slog.Any("o", o), slog.Any("p", &v))
	}
	j, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	out.Write(j)
	x, err := xml.Marshal(inner{v})
	if err != nil {
		t.Fatal(err)
	}
	out.Write(x)
	if strings.Contains(out.String(), text) || strings.Contains(out.String(), fmt.Sprintf("%x", text)) {
		t.Errorf("the text shows: %s", out.String())
	}
	_ = o.u
}

func TestValueJSON(t *testing.T) {
	t.Parallel()
	var v secrets.Value
	if err := json.Unmarshal([]byte(`"canary-text"`), &v); err != nil || !v.Equal(secrets.NewValue(text)) || v.Empty() || v.Len() != len(text) {
		t.Errorf("decode: %v", err)
	}
	for _, bad := range []string{`{"canary-text":1}`, `["canary-text"]`, `null`, `1`} {
		if err := json.Unmarshal([]byte(bad), &v); err == nil || strings.Contains(err.Error(), "canary") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	if (secrets.Value{}).Reveal() != "" || !(secrets.Value{}).Empty() || v.Equal(secrets.NewValue("canary-texT")) {
		t.Error("the empty value, or another text, reads wrong")
	}
}

func guildID(n uint64) snowflake.ID { return snowflake.ID(n) }
