package admin

import "net/http"

// omitDisabled drops records that are off when hide is true.
// list is the records already chosen for the caller and is not modified.
// hide is true when the request asked to leave disabled records out.
// enabled reports whether one record stays. A nil enabled keeps every record.
// It returns list when hide is false or enabled is nil, and a new non-nil
// slice of the records that stay otherwise. It does not fail.
func omitDisabled[T any](list []T, hide bool, enabled func(T) bool) []T {
	if !hide || enabled == nil {
		return list
	}
	out := make([]T, 0, len(list))
	for _, item := range list {
		if enabled(item) {
			out = append(out, item)
		}
	}
	return out
}

// hideOffQuery reports whether r asks a list to leave out disabled records.
// The query hide_off=1 is that request. A nil request, a missing parameter
// and any other value keep the records. It does not fail.
func hideOffQuery(r *http.Request) bool {
	return r != nil && r.URL != nil && r.URL.Query().Get("hide_off") == "1"
}
