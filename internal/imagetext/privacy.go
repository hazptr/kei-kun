package imagetext

import "github.com/hazptr/kei-kun/internal/core"

// Privacy is what the service does with members' data: the program behind its Unix socket reads the text
// in images, the service itself the start of text files, and both are handed on in memory. images and
// logs are whether this run may read either.
func Privacy(images, logs bool) core.Privacy {
	var p core.Privacy
	if images {
		p.Reads = append(p.Reads, msgPrivacyReads())
	}
	if logs {
		p.Reads = append(p.Reads, msgPrivacyReadsLogs())
	}
	return p
}
