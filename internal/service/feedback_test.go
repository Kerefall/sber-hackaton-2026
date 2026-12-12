package service

import (
	"testing"

	"github.com/pulse/career-assistant/internal/domain"
)

func TestNormalizeFeedback(t *testing.T) {
	cases := []struct {
		in        domain.Feedback
		scale     string
		rating    int
		sign      int
		wantError bool
	}{
		{in: domain.Feedback{Vote: "like"}, scale: "vote", rating: 1, sign: 1},
		{in: domain.Feedback{Vote: "Dislike"}, scale: "vote", rating: -1, sign: -1},
		{in: domain.Feedback{Stars: 1}, scale: "stars", rating: 1, sign: -1}, // «1 из 5» — теперь дизлайк
		{in: domain.Feedback{Stars: 3}, scale: "stars", rating: 3, sign: 0},
		{in: domain.Feedback{Stars: 5}, scale: "stars", rating: 5, sign: 1},
		{in: domain.Feedback{Rating: 1}, scale: "vote", rating: 1, sign: 1}, // прежний API
		{in: domain.Feedback{Rating: -1}, scale: "vote", rating: -1, sign: -1},
		{in: domain.Feedback{Rating: 2}, scale: "stars", rating: 2, sign: -1},
		{in: domain.Feedback{Rating: 4}, scale: "stars", rating: 4, sign: 1},
		{in: domain.Feedback{}, wantError: true},
		{in: domain.Feedback{Vote: "like", Stars: 5}, wantError: true},
		{in: domain.Feedback{Vote: "meh"}, wantError: true},
		{in: domain.Feedback{Stars: 6}, wantError: true},
		{in: domain.Feedback{Rating: 7}, wantError: true},
		{in: domain.Feedback{Rating: -2}, wantError: true},
	}
	for i, c := range cases {
		f := c.in
		err := normalizeFeedback(&f)
		if c.wantError {
			if err == nil {
				t.Errorf("%d: ожидалась ошибка для %+v", i, c.in)
			}
			continue
		}
		if err != nil || f.Scale != c.scale || f.Rating != c.rating || f.Sign != c.sign {
			t.Errorf("%d: %+v → scale=%s rating=%d sign=%d err=%v", i, c.in, f.Scale, f.Rating, f.Sign, err)
		}
	}
}
