package filing

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"

	"github.com/hazptr/kei-kun/internal/addrfilter"
	"github.com/hazptr/kei-kun/internal/githubapi/ghhttp"
	"github.com/hazptr/kei-kun/internal/outbound"
)

const (
	// avatarHost serves GitHub's avatars.
	avatarHost = "avatars.githubusercontent.com"
	// avatarSize is the width asked for, avatarLimit the most bytes kept: the picture is stored
	// with the account.
	avatarSize  = "96"
	avatarLimit = 64 << 10
)

// NewAvatarClient is the client avatars are fetched with, without any credential.
func NewAvatarClient() *http.Client {
	return outbound.NewClient(outbound.Options{
		Hosts: []string{avatarHost}, Port443: true, Filter: addrfilter.New(addrfilter.Options{}), ResolveFirst: true,
	})
}

// fetchAvatar returns the picture at rawURL as a data: URL, so the dashboard shows it without
// loading anything from GitHub; "" when it can't: a missing picture stops nothing.
func fetchAvatar(ctx context.Context, client ghhttp.Doer, rawURL, agent string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host != avatarHost {
		return ""
	}
	q := u.Query()
	q.Set("s", avatarSize)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", agent)
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }() // read-only
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	b, err := outbound.Read(resp, avatarLimit, false)
	if err != nil {
		return ""
	}
	kind := http.DetectContentType(b)
	if !slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, kind) {
		return ""
	}
	return "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(b)
}
