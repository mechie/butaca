package demo

import (
	"bytes"
	"fmt"
	"image/jpeg"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/store"
)

// demoAchievement is one of a demo game's achievements. ago is how many
// days ago it was unlocked: 0, locked; undated, with no date.
type demoAchievement struct {
	name, desc string
	rarity     float64 // as Steam sends it; unknown
	ago        int
	hidden     bool
}

const undated, unknown = -1, -1

// demoAchievements are the achievements of the demo's Steam games in the
// library, by app.
func demoAchievements() map[int64][]demoAchievement {
	// Every crop in three amounts: a list longer than a page shows.
	var pastures []demoAchievement
	crops := strings.Fields("Turnip Barley Leek Pumpkin Clover Rye Squash Radish Millet Carrot Lentil Beet Flax Onion Parsnip Quince Sorrel Kale Fennel Plum")
	for i, crop := range crops {
		for j, n := range []int{10, 100, 1000} {
			pastures = append(pastures, demoAchievement{name: fmt.Sprintf("%s ×%d", crop, n), desc: fmt.Sprintf("Harvest %d of them.", n),
				rarity: float64([]int{615 - i, 242 - i, 31 + 9*i}[j]) / 10, ago: 690 - 11*i - 219*j})
		}
	}
	return map[int64][]demoAchievement{
		3910001: { // Orbit Gardener: all of them, marked 100% too
			{name: "Green Thumb", desc: "Plant your first seed.", rarity: 96.1, ago: 509},
			{name: "Light as a Fern", desc: "Lower gravity to a tenth.", rarity: 44.8, ago: 501},
			{name: "Small World", desc: "Walk around the planet in under a minute.", rarity: 31.2, ago: 495},
			{name: "Falling Apples", desc: "Be hit by your own harvest.", rarity: 58.4, ago: 490},
			{name: "New Moon", desc: "Grow a second planet.", rarity: 12.6, ago: 481},
			{name: "Perennial", desc: "Keep one plant alive for a hundred orbits.", rarity: 4.3, ago: 470},
		},
		3910003: { // Lantern Market: under way
			{name: "Closing Time", desc: "Sell out before midnight ten nights in a row.", rarity: 0.7, ago: 2},
			{name: "Regulars", desc: "Know twenty customers by name.", rarity: 8.7, ago: 6},
			{name: "Paper Cuts", desc: "Fold a hundred lanterns by hand.", rarity: 23.1, ago: 13},
			{name: "Rain Check", desc: "Trade through a storm.", rarity: 41.8, ago: 21},
			{name: "The Cat Came Back", desc: "Feed the market cat three nights running.", rarity: 6.2, ago: 28},
			{name: "Good Neighbours", desc: "Lend a stall your spare lamp.", rarity: 68.9, ago: 37},
			{name: "Open for Business", desc: "Set up your stall.", rarity: 94.2, ago: 45},
			{name: "Night Shift", desc: "Trade from dusk to dawn.", rarity: 35.6},
			{name: "One of Each", desc: "Stock every kind of lantern.", rarity: 18.3},
			{name: "Master of Fire", desc: "Finish the festival without a single burnt lantern.", rarity: 0},
			{name: "The Thirteenth Stall", desc: "Find who sells there.", rarity: 7.9, hidden: true},
			{name: "Lights Out", desc: "Let the city go dark.", rarity: unknown, hidden: true},
		},
		3910004: pastures, // Endless Pastures: all of them, and no pass says so
		3910006: { // Tidebound: one left
			{name: "Low Tide", desc: "Reach the first rock.", rarity: 91.0, ago: undated},
			{name: "Keeper", desc: "Light the lamp.", rarity: 72.5, ago: undated},
			{name: "Forty Days", desc: "See the last morning.", rarity: 28.4, ago: 50},
			{name: "Message in a Bottle", desc: "Answer a letter.", rarity: 33.9, ago: 48},
			{name: "Dry Feet", desc: "Spend a day without touching the water.", rarity: 9.1, ago: 44},
			{name: "No Lifeboats", desc: "Finish without leaving the lighthouse.", rarity: 6.3},
		},
	}
}

// demoInbox are the achievements unlocked in the inbox's games, as the
// sync counts them: not described until they're in the library.
var demoInbox = []struct {
	app             int64
	unlocked, total int
	first           int // days ago
}{
	{3910010, 5, 14, 60},  // Ridge Runner
	{3910014, 24, 24, 90}, // Pebble Kingdoms
	{3910015, 0, 9, 0},    // Kite Season
}

func (sd *seeder) achievements() {
	at := func(ago int) time.Time {
		if ago == undated {
			return time.Time{}
		}
		return sd.now.AddDate(0, 0, -ago).Truncate(time.Hour)
	}
	unlocks := map[int64][]store.SteamUnlock{}
	var progress []store.SteamProgress
	for app, list := range sd.steamAchievements() {
		described := make([]store.SteamAchievement, len(list))
		for i, a := range list {
			key := fmt.Sprintf("ACH_%02d", i+1)
			described[i] = store.SteamAchievement{Key: key, Name: a.name, Description: a.desc, Hidden: a.hidden, Rarity: a.rarity,
				Icon: fmt.Sprintf("%d_%s.jpg", app, key)}
			if a.ago != 0 {
				unlocks[app] = append(unlocks[app], store.SteamUnlock{Key: key, At: at(a.ago)})
			}
		}
		progress = append(progress, store.SteamProgress{AppID: app, Unlocked: len(unlocks[app]), Total: len(list)})
		sd.do("describing achievements", func() error {
			_, err := sd.shared.SaveSteamAchievements(sd.ctx, app, described, sd.now)
			return err
		})
	}
	for _, g := range demoInbox {
		progress = append(progress, store.SteamProgress{AppID: g.app, Unlocked: g.unlocked, Total: g.total})
		for i := range g.unlocked {
			unlocks[g.app] = append(unlocks[g.app], store.SteamUnlock{Key: fmt.Sprintf("ACH_%02d", i+1), At: at(g.first - i)})
		}
	}
	sd.do("counting achievements", func() error { return sd.s.SaveSteamProgress(sd.ctx, sd.u, demoSteamID, progress) })
	for app, list := range unlocks {
		sd.do("unlocking achievements", func() error { return sd.s.SaveSteamUnlocks(sd.ctx, sd.u, app, demoSteamID, list) })
	}
}

// achievementIcons gives the achievements stand-in icons, but for one
// that couldn't be had.
func (sd *seeder) achievementIcons(dir string) error {
	for app := range sd.steamAchievements() {
		icons, err := sd.shared.SteamIconsToFetch(sd.ctx, app, 1000)
		if err != nil {
			return err
		}
		for _, icon := range icons {
			var file string
			if icon != "3910003_ACH_04.jpg" {
				var buf bytes.Buffer
				if err := jpeg.Encode(&buf, coverImage(icon, 64, 64), &jpeg.Options{Quality: 85}); err != nil {
					return err
				}
				if file, err = covers.SavePhoto(dir, buf.Bytes(), nil); err != nil {
					return err
				}
			}
			if err := sd.shared.SetSteamIcon(sd.ctx, app, icon, file); err != nil {
				return err
			}
		}
	}
	return nil
}
