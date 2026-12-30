# The status page and the DunneCorp UI standard

The status page and the Windows tray icon follow the DunneCorp UI standard, version 7. The standard is
not part of this repository, so what the page depends on is restated here.

## Adopted

- **Looks:** System, Day and Night. Contrast is a separate switch with its own colour sets, and follows the
  system unless you choose. Text size is Standard, Large or Larger. The choices stay in the browser.
- **Colours** are only in `web/tokens.css`. `contrast_test.go` measures every pair the page uses, and fails
  if a colour appears anywhere else.
- **Type:** Manrope, bundled in `web/fonts` with its licence. Nothing is loaded from elsewhere.
- **Controls:** one raised button per view, sunken fields, everything else flat. Taking a claim away comes
  last, in the danger colour, and asks first. So do stopping a job and starting one early.
- **Never colour alone:** a late job, a warning and a taken GPU all say so in words. In the tray icon the
  height of each gauge carries the meaning.
- **Focus:** a 3 px achromatic ring. A redraw keeps the keyboard's place.
- **Empty lists say why they are empty.** A control that can't work now stays visible, with its reason.
- No sideways scrolling at 320 px. Touch targets are 44 px. Forced colours are supported.

## Departures

- **No splash, start page or navigation:** it is one page about one thing. The help is a second page, linked from the band.
- **No interface icons:** every control has a word.
- **The appearance controls are plain system menus** in the band, so they work the same everywhere.
- **No separate accessibility page.** The limits are listed in the documentation.
