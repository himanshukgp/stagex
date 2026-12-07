package eventadmin

import (
	"fmt"
	"net/http"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// ParticipationTypes are the formats an event category may advertise
// (participant migration 002: solo | duet | group).
var ParticipationTypes = map[string]bool{"solo": true, "duet": true, "group": true}

// CategoryState is what decides whether an event category may be edited.
type CategoryState struct {
	ParticipationType string
	Fee               float64
	// ActiveEntries counts entries in paid registrations and live drafts.
	ActiveEntries int
	// AnyEntries counts every entry row ever made, including expired or
	// discarded drafts and cancelled registrations: financial history.
	AnyEntries int
}

// CategoryEdit is the requested change (gap analysis #2, A3).
type CategoryEdit struct {
	ParticipationType string  `json:"participationType"`
	Fee               float64 `json:"fee"`
}

// DecideCategoryEdit is the one rule for editing an event category.
//
//   - The type must be one of ParticipationTypes, and the fee non-negative.
//   - The TYPE cannot change once anyone holds an active entry: people who
//     entered as a solo must not silently become half of a duet.
//   - The FEE may change at any time. It prices future registrations only:
//     every registration stores its own total, and a payment settles against
//     that stored amount, so existing orders keep their price. A live draft
//     at the old fee is not reused for the new fee: the next Continue
//     replaces it at the new price.
func DecideCategoryEdit(cur CategoryState, next CategoryEdit) error {
	if !ParticipationTypes[next.ParticipationType] {
		return httpx.ErrBadRequest("type must be solo, duet or group")
	}
	if next.Fee < 0 {
		return httpx.ErrBadRequest("fee cannot be negative")
	}
	if next.ParticipationType != cur.ParticipationType && cur.ActiveEntries > 0 {
		return httpx.NewError(http.StatusConflict, "category_in_use", fmt.Sprintf(
			"%d participant(s) already entered this category as %s; its type can no longer change",
			cur.ActiveEntries, cur.ParticipationType))
	}
	return nil
}

// DecideCategoryRemoval refuses to delete a category that any registration
// ever referenced: those entries are financial history.
func DecideCategoryRemoval(cur CategoryState) error {
	if cur.AnyEntries > 0 {
		return httpx.NewError(http.StatusConflict, "category_in_use",
			"registrations reference this category, so it cannot be removed; you can still change its fee")
	}
	return nil
}
