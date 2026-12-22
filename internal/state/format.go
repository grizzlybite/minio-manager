package state

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// BytesPerGB is the size of one quota_gb unit (GiB), as applied to MinIO.
const BytesPerGB = 1 << 30

// quotaBytes converts a quota_gb value to bytes; 0 means no quota.
func quotaBytes(gb int64) uint64 {
	if gb <= 0 {
		return 0
	}
	return uint64(gb) * BytesPerGB
}

func fmtBool(b bool) string { return strconv.FormatBool(b) }

// fmtQuota renders a quota in quota_gb units, or in bytes when it is not a
// whole number of GiB (a quota set outside minio-manager).
func fmtQuota(b uint64) string {
	switch {
	case b == 0:
		return "none"
	case b%BytesPerGB == 0:
		return strconv.FormatUint(b/BytesPerGB, 10)
	default:
		return strconv.FormatUint(b, 10) + " bytes"
	}
}

func fmtDays(d int) string {
	if d == 0 {
		return "none"
	}
	return strconv.Itoa(d)
}

// fmtTags renders tags as {k=v, ...} sorted by key.
func fmtTags(tags map[string]string) string {
	parts := make([]string, 0, len(tags))
	for _, k := range slices.Sorted(maps.Keys(tags)) {
		parts = append(parts, k+"="+tags[k])
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

// fmtList renders a list as [a, b] sorted.
func fmtList(items []string) string {
	return fmt.Sprintf("[%s]", strings.Join(slices.Sorted(slices.Values(items)), ", "))
}
