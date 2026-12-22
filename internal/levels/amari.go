package levels

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/disgoorg/snowflake/v2"
)

// The Amari import's file and its pure part (ADR 0015 §12 and its 2026-12-22 amendment): reading
// Amari's leaderboard export, Amari's curve, the mapping onto ours, and the report's counts. The
// transaction around it is importer.go's.

const (
	// maxImportRows bounds the members a file may hold.
	maxImportRows = 200_000
	// maxAmariExp bounds a row's XP, far above any real count, so the curve's arithmetic stays
	// within int64.
	maxAmariExp int64 = 1_000_000_000_000
	// maxListed is how many curve mismatches a report lists; the rest are counted.
	maxListed = 100
	// topRows is how many members, most XP first, a report lists.
	topRows = 20
	// maxNameRunes cuts a member's or role's name from the file.
	maxNameRunes = 100
	// maxAmariRewards and maxAmariRoles bound the file's rewards and roles, far above Discord's 250
	// roles.
	maxAmariRewards = 1000
	maxAmariRoles   = 1000
)

// AmariFile is a leaderboard export, as read (ReadAmari).
type AmariFile struct {
	// Guild is the server the export is of.
	Guild snowflake.ID
	// GuildName and TakenAt are the file's, shown as they are.
	GuildName, TakenAt string
	// Pages is the export's own record of how it read the leaderboard.
	Pages AmariPages
	// Members are the leaderboard's rows, in the file's order.
	Members []AmariMember
	// Rewards are Amari's level rewards, by level then role; RoleNames and RoleColors the
	// file's roles (a role it doesn't list has neither).
	Rewards    []AmariReward
	RoleNames  map[snowflake.ID]string
	RoleColors map[snowflake.ID]int
}

// AmariPages is the export's record of reading the leaderboard page by page, and the rows it
// holds (Members).
type AmariPages struct {
	TotalCount, Read, Available, Failed, OrderViolations, Members int
	// Recorded is whether the file has the record: total_count, pages_read and pages_available.
	Recorded bool
}

// Complete is whether the export read every page in order: the record there, no failed page,
// every page available read, no row out of order, and every member Amari counted held.
func (p AmariPages) Complete() bool {
	return p.Recorded && p.Failed == 0 && p.Read >= p.Available && p.OrderViolations == 0 &&
		p.Members >= p.TotalCount
}

// AmariMember is one leaderboard row.
type AmariMember struct {
	User  snowflake.ID
	Name  string
	Exp   int64
	Level int
}

// AmariReward is one of Amari's level rewards.
type AmariReward struct {
	Role  snowflake.ID
	Level int
}

// amariJSON is the export's shape; fields the import doesn't use (the weekly leaderboard, each
// row's weeklyExp, the paging details) are skipped. The arrays and the roles are capped as they
// decode, and the failed pages and order violations only counted, so a file's size bounds what
// it holds in memory.
type amariJSON struct {
	Guild       string           `json:"guild"`
	GuildName   string           `json:"guild_name"`
	TakenAt     string           `json:"taken_at"`
	Rewards     amariRewardsJSON `json:"rewards"`
	Roles       amariRolesJSON   `json:"roles"`
	Leaderboard *amariBoardJSON  `json:"leaderboard"`
}

type amariBoardJSON struct {
	TotalCount      *int             `json:"total_count"`
	PagesRead       *int             `json:"pages_read"`
	PagesAvailable  *int             `json:"pages_available"`
	FailedPages     arrayCount       `json:"failed_pages"`
	OrderViolations arrayCount       `json:"order_violations"`
	Members         amariMembersJSON `json:"members"`
}

type amariMemberJSON struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Exp      *int64 `json:"exp"`
	Level    *int   `json:"level"`
}

type amariRewardJSON struct {
	RoleID string `json:"roleID"`
	Level  int    `json:"level"`
}

type amariRoleJSON struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

type (
	amariMembersJSON []amariMemberJSON
	amariRewardsJSON []amariRewardJSON
	amariRolesJSON   map[string]amariRoleJSON
)

// UnmarshalJSON decodes the rows one at a time, refusing more than maxImportRows.
func (m *amariMembersJSON) UnmarshalJSON(b []byte) (err error) {
	*m, err = decodeCapped[amariMemberJSON](b, maxImportRows, "members")
	return err
}

// UnmarshalJSON decodes the rewards one at a time, refusing more than maxAmariRewards.
func (r *amariRewardsJSON) UnmarshalJSON(b []byte) (err error) {
	*r, err = decodeCapped[amariRewardJSON](b, maxAmariRewards, "rewards")
	return err
}

// UnmarshalJSON decodes the roles one at a time, refusing more than maxAmariRoles.
func (r *amariRolesJSON) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	out := amariRolesJSON{}
	for dec.More() {
		if len(out) == maxAmariRoles {
			return fmt.Errorf("over %d roles", maxAmariRoles)
		}
		k, err := dec.Token()
		if err != nil {
			return err //nolint:wrapcheck // ReadAmari wraps it
		}
		var v amariRoleJSON
		if err := dec.Decode(&v); err != nil {
			return err //nolint:wrapcheck // ReadAmari wraps it
		}
		key, _ := k.(string) // an object's key is a string
		out[key] = v
	}
	*r = out
	return nil
}

// decodeCapped decodes the JSON array b one element at a time, refusing more than limit; null is
// none.
func decodeCapped[T any](b []byte, limit int, what string) ([]T, error) {
	if string(b) == "null" {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := expectDelim(dec, '['); err != nil {
		return nil, err
	}
	var out []T
	for dec.More() {
		if len(out) == limit {
			return nil, fmt.Errorf("over %d %s", limit, what)
		}
		var v T
		if err := dec.Decode(&v); err != nil {
			return nil, err //nolint:wrapcheck // ReadAmari wraps it
		}
		out = append(out, v)
	}
	return out, nil
}

// expectDelim reads dec's next token, which must be d.
func expectDelim(dec *json.Decoder, d json.Delim) error {
	t, err := dec.Token()
	if err != nil {
		return err //nolint:wrapcheck // ReadAmari wraps it
	}
	if t != d {
		return fmt.Errorf("want %v, have %v", d, t)
	}
	return nil
}

// arrayCount is a JSON array's length, counted by scanning its bytes without decoding or keeping
// an element; null is 0.
type arrayCount int

// UnmarshalJSON counts b's top-level elements. The decoder has checked b is one valid JSON value.
func (c *arrayCount) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*c = 0
		return nil
	}
	if len(b) < 2 || b[0] != '[' {
		return errors.New("not an array")
	}
	inner := bytes.TrimSpace(b[1 : len(b)-1])
	if len(inner) == 0 {
		*c = 0
		return nil
	}
	*c = arrayCount(topLevelCommas(inner) + 1)
	return nil
}

// topLevelCommas counts the commas in the valid JSON elements b that separate them: those
// outside strings, arrays and objects.
func topLevelCommas(b []byte) int {
	n, depth := 0, 0
	inStr, esc := false, false
	for _, ch := range b {
		if inStr {
			switch {
			case esc:
				esc = false
			case ch == '\\':
				esc = true
			case ch == '"':
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case ',':
			if depth == 0 {
				n++
			}
		}
	}
	return n
}

// ErrAmariFile is a file that isn't a readable leaderboard export; the wrapping error says why.
var ErrAmariFile = errors.New("not an Amari leaderboard export")

// ReadAmari decodes a leaderboard export from r. It refuses (ErrAmariFile) anything but one JSON
// object with the server and the leaderboard, a member without a user ID, XP or level, negative
// or out-of-range values, more than maxImportRows members, and a member listed twice. The levels
// aren't checked against the curve here: that is the report's (curve mismatches).
func ReadAmari(r io.Reader) (AmariFile, error) {
	var raw amariJSON
	dec := json.NewDecoder(r)
	if err := dec.Decode(&raw); err != nil {
		return AmariFile{}, fmt.Errorf("%w: %w", ErrAmariFile, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return AmariFile{}, fmt.Errorf("%w: data after the object", ErrAmariFile)
	}
	guild, err := parseID(raw.Guild)
	if err != nil {
		return AmariFile{}, fmt.Errorf("%w: guild: %w", ErrAmariFile, err)
	}
	lb := raw.Leaderboard
	if lb == nil {
		return AmariFile{}, fmt.Errorf("%w: no leaderboard", ErrAmariFile)
	}
	f := AmariFile{
		Guild: guild, GuildName: cut(raw.GuildName), TakenAt: cut(raw.TakenAt),
		Pages: AmariPages{
			TotalCount: deref(lb.TotalCount), Read: deref(lb.PagesRead), Available: deref(lb.PagesAvailable),
			Failed: int(lb.FailedPages), OrderViolations: int(lb.OrderViolations), Members: len(lb.Members),
			Recorded: lb.TotalCount != nil && lb.PagesRead != nil && lb.PagesAvailable != nil,
		},
		Members:   make([]AmariMember, 0, len(lb.Members)),
		RoleNames: map[snowflake.ID]string{}, RoleColors: map[snowflake.ID]int{},
	}
	if err := readMembers(&f, &raw); err != nil {
		return AmariFile{}, err
	}
	if err := readRewards(&f, &raw); err != nil {
		return AmariFile{}, err
	}
	return f, nil
}

// readMembers checks raw's leaderboard rows into f.Members.
func readMembers(f *AmariFile, raw *amariJSON) error {
	seen := make(map[snowflake.ID]struct{}, len(raw.Leaderboard.Members))
	for i, m := range raw.Leaderboard.Members {
		id, err := parseID(m.ID)
		switch {
		case err != nil:
			return fmt.Errorf("%w: member %d: id: %w", ErrAmariFile, i+1, err)
		case m.Exp == nil || m.Level == nil:
			return fmt.Errorf("%w: member %s: no exp or level", ErrAmariFile, id)
		case *m.Exp < 0 || *m.Exp > maxAmariExp || *m.Level < 0 || *m.Level > math.MaxInt32:
			return fmt.Errorf("%w: member %s: exp or level out of range", ErrAmariFile, id)
		}
		if _, dup := seen[id]; dup {
			return fmt.Errorf("%w: member %s listed twice", ErrAmariFile, id)
		}
		seen[id] = struct{}{}
		f.Members = append(f.Members, AmariMember{User: id, Name: cut(m.Username), Exp: *m.Exp, Level: *m.Level})
	}
	return nil
}

// readRewards checks raw's rewards into f.Rewards, by level then role, and its roles' names and
// colours into f.RoleNames and f.RoleColors.
func readRewards(f *AmariFile, raw *amariJSON) error {
	for _, rw := range raw.Rewards {
		id, err := parseID(rw.RoleID)
		if err != nil || rw.Level < 1 {
			return fmt.Errorf("%w: reward %q at level %d", ErrAmariFile, rw.RoleID, rw.Level)
		}
		f.Rewards = append(f.Rewards, AmariReward{Role: id, Level: rw.Level})
	}
	slices.SortFunc(f.Rewards, func(a, b AmariReward) int { return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.Role, b.Role)) })
	for k, role := range raw.Roles {
		id, err := parseID(k)
		if err != nil {
			continue // a role the file lists under a key that isn't an ID names nothing
		}
		f.RoleNames[id] = cut(role.Name)
		if c, err := strconv.ParseUint(strings.TrimPrefix(role.Color, "#"), 16, 24); err == nil {
			f.RoleColors[id] = int(c)
		}
	}
	return nil
}

// parseID is a non-zero snowflake written as a decimal string.
func parseID(s string) (snowflake.ID, error) {
	id, err := snowflake.Parse(s)
	if err != nil || id == 0 || strings.HasPrefix(s, "+") {
		return 0, fmt.Errorf("%q is not an ID", s)
	}
	return id, nil
}

// deref is *p, 0 for nil.
func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// cut is s cut to maxNameRunes runes, a copy when cut so the rest is freed.
func cut(s string) string {
	n := 0
	for i := range s {
		if n == maxNameRunes {
			return strings.Clone(s[:i])
		}
		n++
	}
	return s
}

// AmariCum is Amari's total XP for level l: 0 for level 0, 35 + 20(l − 1)² from level 1 (checked
// against a full export: every row's level is this curve's at its XP).
func AmariCum(l int) int64 {
	if l <= 0 {
		return 0
	}
	n := int64(l) - 1
	return 35 + 20*n*n
}

// AmariLevel is Amari's level at exp: the largest l with AmariCum(l) ≤ exp; 0 below 35.
func AmariLevel(exp int64) int {
	if exp < AmariCum(1) {
		return 0
	}
	// The root of (exp − 35) / 20, corrected for the float's rounding.
	n := int64(math.Sqrt(float64((exp - 35) / 20)))
	for n > 0 && 20*n*n > exp-35 {
		n--
	}
	for 20*(n+1)*(n+1) <= exp-35 {
		n++
	}
	return int(n) + 1
}

// MapXP is our XP for an Amari member at level l with exp, by mode: MapRaw takes exp as it is;
// MapLevels places them at our level l with their progress through Amari's level l, as a share of
// our level's need (ADR 0015 E2): Cum(l) + ⌊(exp − AmariCum(l)) × Need(l) / AmariNeed(l)⌋, the
// progress kept within the level. Both are capped at MaxXP; a level past MaxLevel is MaxXP.
func MapXP(mode string, l int, exp int64) int64 {
	if mode == MapRaw {
		return min(exp, MaxXP)
	}
	if l > MaxLevel {
		return MaxXP
	}
	into := min(max(exp-AmariCum(l), 0), AmariCum(l+1)-AmariCum(l)-1)
	// into < AmariNeed(l) ≤ 20(2·MaxLevel+1) and Need(l) ≤ Need(MaxLevel): the product fits.
	progress := into * Need(l) / (AmariCum(l+1) - AmariCum(l))
	return min(Cum(l)+progress, MaxXP)
}

// importRow is one member of a file as the import sees it: the file's row, the XP we hold now
// (have: whether we hold a row), and the XP the mapping gives.
type importRow struct {
	m        AmariMember
	cur      int64
	have     bool
	mapped   int64
	mismatch bool
}

// changed is whether the import writes the row: a new member with XP, or a held one whose XP
// differs.
func (r *importRow) changed() bool {
	if !r.have {
		return r.mapped > 0
	}
	return r.cur != r.mapped
}

// planImport is a file mapped against the XP we hold: every row, the report's counts and the refusals.
func planImport(f *AmariFile, bound snowflake.ID, cur map[snowflake.ID]int64, o ImportOptions) ([]importRow, ImportReport) {
	rows := make([]importRow, len(f.Members))
	rep := ImportReport{
		DryRun: o.DryRun, Map: o.mapMode(), Rows: len(f.Members),
		File: ImportFile{
			Guild: f.Guild, Name: f.GuildName, TakenAt: f.TakenAt, Bound: bound,
			Pages: ImportPages{
				Recorded: f.Pages.Recorded, Members: f.Pages.Members,
				Total: f.Pages.TotalCount, Read: f.Pages.Read, Available: f.Pages.Available,
				Failed: f.Pages.Failed, OrderViolations: f.Pages.OrderViolations,
			},
		},
		Refusals: []ImportProblem{}, Warnings: []ImportProblem{}, Mismatches: []Mismatch{},
	}
	hist := map[int]*LevelCount{}
	count := func(l int) *LevelCount {
		if hist[l] == nil {
			hist[l] = &LevelCount{Level: l}
		}
		return hist[l]
	}
	for i := range f.Members {
		m := f.Members[i]
		r := importRow{m: m, mapped: MapXP(rep.Map, m.Level, m.Exp)}
		r.cur, r.have = cur[m.User]
		if lv := AmariLevel(m.Exp); lv != m.Level {
			r.mismatch = true
			rep.MismatchCount++
			if len(rep.Mismatches) < maxListed {
				rep.Mismatches = append(rep.Mismatches, Mismatch{User: m.User, Name: m.Name, Exp: m.Exp, Level: m.Level, Curve: lv})
			}
		}
		switch {
		case !r.changed():
			rep.Unchanged++
		case r.have:
			rep.Change++
		default:
			rep.Insert++
		}
		count(m.Level).Amari++
		count(Level(r.mapped)).Mapped++
		count(Level(r.cur)).Current++
		rows[i] = r
	}
	for _, c := range hist {
		rep.Levels = append(rep.Levels, *c)
	}
	slices.SortFunc(rep.Levels, func(a, b LevelCount) int { return cmp.Compare(a.Level, b.Level) })
	rep.Top = topOf(rows)
	rep.Refusals, rep.Warnings = refusals(f, bound, rep.MismatchCount, o)
	return rows, rep
}

// topOf is the topRows members with the most Amari XP (ties by user), with their XP before and
// after.
func topOf(rows []importRow) []TopRow {
	idx := make([]int, len(rows))
	for i := range idx {
		idx[i] = i
	}
	slices.SortFunc(idx, func(a, b int) int {
		return cmp.Or(cmp.Compare(rows[b].m.Exp, rows[a].m.Exp), cmp.Compare(rows[a].m.User, rows[b].m.User))
	})
	out := make([]TopRow, 0, min(len(idx), topRows))
	for _, i := range idx[:min(len(idx), topRows)] {
		r := rows[i]
		out = append(out, TopRow{
			User: r.m.User, Name: r.m.Name, Exp: r.m.Exp, AmariLevel: r.m.Level,
			OldXP: r.cur, NewXP: r.mapped, Level: Level(r.mapped),
		})
	}
	return out
}

// refusals are what keeps f from being written, and the refusals o overrides, which become
// warnings. The count of earlier imports is the transaction's (importer.go).
func refusals(f *AmariFile, bound snowflake.ID, mismatches int, o ImportOptions) (refused, warned []ImportProblem) {
	refused, warned = []ImportProblem{}, []ImportProblem{}
	if f.Guild != bound {
		refused = append(refused, ProblemGuild)
	}
	if !f.Pages.Complete() {
		if o.AllowIncomplete {
			warned = append(warned, ProblemIncomplete)
		} else {
			refused = append(refused, ProblemIncomplete)
		}
	}
	if mismatches > 0 {
		refused = append(refused, ProblemCurve)
	}
	return refused, warned
}

// rewardMatches are Amari's rewards beside ours: each of Amari's roles with its Amari level and
// ours (0: none), then our rewards Amari lacks, by level. Names and colours are the file's.
func rewardMatches(f *AmariFile, ours []reward) []RewardMatch {
	out := []RewardMatch{}
	level := make(map[snowflake.ID]int, len(ours))
	for _, r := range ours {
		level[r.role] = r.level
	}
	inFile := map[snowflake.ID]bool{}
	for _, r := range f.Rewards {
		inFile[r.Role] = true
		out = append(out, RewardMatch{
			Role: r.Role, Name: f.RoleNames[r.Role], Color: f.RoleColors[r.Role], Amari: r.Level, Ours: level[r.Role],
		})
	}
	for _, r := range ours {
		if !inFile[r.role] {
			out = append(out, RewardMatch{Role: r.role, Name: f.RoleNames[r.role], Color: f.RoleColors[r.role], Ours: r.level})
		}
	}
	return out
}
