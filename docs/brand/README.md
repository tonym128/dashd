# dashd brand

The mark is a lowercase d whose bowl is a gauge: the arc fills like a plan-limit window and the needle shows the pace.

| File | Use |
|---|---|
| `dashd-icon.svg` | App icon and favicon: the mark on a dark rounded tile |
| `dashd-logo-dark.svg` | Mark and wordmark for dark backgrounds |
| `dashd-logo-light.svg` | Mark and wordmark for light backgrounds |
| `dashd-mark.svg` | The mark alone, in `currentColor` with the amber arc, for inline use |

Colours: ink `#111318` / `#ECEFF4`, gauge amber `#F5A524`. The wordmark is Space Grotesk Bold, with system sans-serif fonts as the fallback.

The dashboard's app icons (`internal/web/assets/*.png`: 192 and 512 pixels, a maskable 512 and the 180-pixel Apple touch icon) are drawn from `dashd-icon.svg`. After changing it, redraw them with `DASHD_UPDATE_ICONS=1 go test ./internal/web -run TestIconsMatchTheBrandMark`; without the variable that test checks they still match.

The tray app draws the same mark in code (`tray/icon.go`), with the arc filled to the tightest limit's percentage and coloured by level.
