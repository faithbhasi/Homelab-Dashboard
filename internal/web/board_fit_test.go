package web

import "testing"

func TestFitPlacesFillEachRowAndShareItsHeight(t *testing.T) {
	items := []boardItem{
		{Key: "w1", P: Place{0, 0, 5, 2}}, {Key: "w2", P: Place{5, 0, 4, 4}}, {Key: "w3", P: Place{9, 0, 2, 1}}, // stops at column 11
		{Key: "w4", P: Place{2, 4, 6, 3}},  // starts late and stops short
		{Key: "w5", P: Place{0, 7, 12, 2}}, // already full
		{Key: "w6", P: Place{0, 9, 8, 2}}, {Key: "w7", P: Place{8, 9, 4, 1}},
	}
	got := fitPlaces(items, 12)
	want := map[string]fitPlace{
		"w1": {0, 5, 4}, "w2": {5, 4, 4}, "w3": {9, 3, 4},
		"w4": {0, 12, 3}, "w5": {0, 12, 2}, "w6": {0, 8, 2}, "w7": {8, 4, 2},
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: got %+v want %+v", k, got[k], w)
		}
	}
}

func TestStackedWidgetsKeepTheirColumn(t *testing.T) {
	// Notifications with the Check button under it, and Health beside them
	items := []boardItem{{Key: "w1", P: Place{0, 0, 4, 2}}, {Key: "w2", P: Place{4, 0, 6, 3}}, {Key: "w3", P: Place{4, 3, 6, 1}}}
	got := fitPlaces(items, 12)
	if got["w2"].X != 4 || got["w2"].W != 8 || got["w3"].W != 8 || got["w1"].W != 4 {
		t.Errorf("stacked column: %+v", got)
	}
}
