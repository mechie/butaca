package store

// Rating is what the user says of a pass or a board game: a score, that
// they won't give one (Declined), or, zero, nothing yet.
type Rating struct {
	Score    int // 1–10; 0 = none
	Declined bool
}

func (r Rating) validate() error {
	if r.Score < 0 || r.Score > 10 || r.Declined && r.Score != 0 {
		return invalid("score", "error.score")
	}
	return nil
}

// ScoreFilter narrows a list to what has no score; "" doesn't filter.
type ScoreFilter string

const (
	Unscored      ScoreFilter = "unscored" // whether or not the user means to score it
	PendingRating ScoreFilter = "pending"  // finished, neither scored nor declined
)
