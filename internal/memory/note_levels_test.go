package memory

import "testing"

func TestResolveUserNoteLevel(t *testing.T) {
	cases := []struct {
		name     string
		explicit int
		public   bool
		borg     string
		locked   bool
		want     int
	}{
		{"default private", 0, false, "", false, DefaultPrivateNoteLevel},
		{"public plaintext keeps L0", 0, true, "", false, 0},
		{"borg group keeps L0", 0, false, "grp", false, 0},
		{"explicit level wins", 40, false, "", false, 40},
		{"locked", 0, false, "", true, LockedNoteLevel},
		{"locked beats lower explicit", 25, false, "", true, LockedNoteLevel},
		{"locked keeps higher explicit", 90, false, "", true, 90},
		{"locked beats public", 0, true, "", true, LockedNoteLevel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveUserNoteLevel(tc.explicit, tc.public, tc.borg, tc.locked); got != tc.want {
				t.Fatalf("ResolveUserNoteLevel = %d, want %d", got, tc.want)
			}
		})
	}
}
