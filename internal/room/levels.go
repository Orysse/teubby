package room

import "math"

// XP rates. Changing them only affects what is earned from then on.
const (
	xpTrack       = 10 // a track played to the end
	xpAchievement = 50
)

// LevelFloor is the XP at which level n starts: 0, 100, 300, 600, 1000…
func LevelFloor(n int) int64 { return 50 * int64(n) * int64(n-1) }

// Level returns the level reached with xp, from 1.
func Level(xp int64) int {
	n := int((1 + math.Sqrt(1+float64(xp)/12.5)) / 2)
	for LevelFloor(n+1) <= xp { // the square root may round down at a floor
		n++
	}
	return n
}

// levelTitles are French source texts, translated by the front; each holds until the next one.
var levelTitles = []struct {
	from  int
	title string
}{
	{1, "Auditeur libre"}, {2, "Pousse-bouton"}, {3, "Stagiaire platines"}, {5, "Ambianceur"}, {7, "Selecta"},
	{10, "DJ de mariage"}, {13, "Chauffeur de salle"}, {16, "Tête d'affiche"}, {20, "Patron du son"}, {30, "Légende vivante"},
}

func LevelTitle(level int) string {
	title := ""
	for _, t := range levelTitles {
		if level >= t.from {
			title = t.title
		}
	}
	return title
}
