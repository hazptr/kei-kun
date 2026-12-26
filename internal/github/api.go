package github

import (
	"time"

	"github.com/disgoorg/snowflake/v2"
)

// The Fixes page's API (ADR 0027 §6) and what the repositories' label fields offer: paths and wire types. tygo turns this file into
// web/src/api/gen/github.ts (tygo.yaml); it holds only types and constants that go on the wire.

// The section's routes are under /api/m/github, with the filing half's.

// PathFixes is GET: the closed issues some channel asked about, a webapi.Page of Fix, the newest closing
// first. Filters: status (one FixStatus), before (the cursor) and limit.
const PathFixes = "/fixes"

// PathLabels is GET: the labels on the repositories' stored issues, a Labels.
const PathLabels = "/labels"

// Labels are the labels each stored repository's issues have.
type Labels struct {
	Repositories []RepositoryLabels `json:"repositories"`
}

// RepositoryLabels are the labels on a repository's issues that a label setting can hold, as the most used
// spelling has them: the most used first, at most 200.
type RepositoryLabels struct {
	Repo   string   `json:"repo"` // as the settings name it
	Labels []string `json:"labels"`
}

// FixStatus is what came of a closed issue.
type FixStatus string

// Statuses: waiting for its publish, out, its extension removed; and those nothing is said about.
const (
	FixStatusWaiting    FixStatus = "waiting"
	FixStatusOut        FixStatus = "out"
	FixStatusRemoved    FixStatus = "removed"
	FixStatusByHand     FixStatus = "by_hand"
	FixStatusNotPlanned FixStatus = "not_planned"
	FixStatusDuplicate  FixStatus = "duplicate"
	FixStatusNoVersion  FixStatus = "no_version"
	FixStatusSeveral    FixStatus = "several" // more than one repository lists the extension
	FixStatusWithdrawn  FixStatus = "withdrawn"
)

// FixResult is what came of telling a channel; "" nothing yet.
type FixResult string

// Results.
const (
	FixResultNone         FixResult = ""
	FixResultSent         FixResult = "sent"
	FixResultTrial        FixResult = "trial"
	FixResultGone         FixResult = "gone"
	FixResultLocked       FixResult = "locked"
	FixResultNoPermission FixResult = "no_permission"
	FixResultFailed       FixResult = "failed"
	FixResultExpired      FixResult = "expired"
)

// Fix is one closing of an issue.
type Fix struct {
	ID          int64          `json:"id"`
	Repo        string         `json:"repo"` // owner/name
	Number      int            `json:"number"`
	Title       string         `json:"title"`
	URL         string         `json:"url"`
	Status      FixStatus      `json:"status"`
	Extensions  []FixExtension `json:"extensions"` // those that are out or were removed
	ClosedAt    time.Time      `json:"closedAt"`
	PublishedAt *time.Time     `json:"publishedAt" tstype:"string | null,required"` // null: not published
	Channels    []FixChannel   `json:"channels"`                                    // first come first, the first 20
	Total       int            `json:"total"`                                       // of the channels
}

// FixExtension is an extension of a Fix.
type FixExtension struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// FixChannel is a channel that asked about a Fix.
type FixChannel struct {
	ID     snowflake.ID `json:"id"`
	Name   string       `json:"name"` // "" when the bot's cache doesn't hold it
	Jump   string       `json:"jump"` // the message that asked
	Result FixResult    `json:"result"`
}
