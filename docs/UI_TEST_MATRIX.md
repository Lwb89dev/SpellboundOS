# SpellboundOS native UI — test matrix

All tests run on the host (`cd pixel-watch3 && go test ./...`; 260 tests in the
`watch` package at the time of writing) against the memory display backend at
**456×456 and 408×408** (`uiTestSizes`). Nothing here has been run on the
watch; see "Not covered" at the bottom.

```
go vet ./...
go test ./...                    # ~19 s
go test -race ./...              # ~52 s
SPELLBOUND_UI_GALLERY=../docs/ui/gallery SPELLBOUND_UI_GALLERY_ACCENTS=1 \
    go test -run TestUIGallery . # regenerate the screenshots
go test -run xxx -bench 'Clear|Convert|Render' .
```

## What is checked, by area

| Area | Tests (all in `pixel-watch3/`) |
| --- | --- |
| Theme and accent | `TestThemeDefaultIsOutkastOrange`, `TestAccentPresetsAreValidAndReadable`, `TestParseHexColor`, `TestOnAccentAlwaysReadableOnAnyColour`, `TestConfigThemeMigrationAndFallbacks`, `TestAccentPickerAppliesLiveAndPersists` |
| Typography | `TestTypographyMeasuresWrapsAndKeepsEveryCharacter`, `TestTypographyScalesWithDisplayAndTextSize`, `TestBitmapFallbackStillDraws` |
| Geometry at 456/408 | `TestMetricsCircleGeometry`, `TestFillRoundRectFullCircleIsSymmetric`, `TestEveryScreenFitsTheCircle` (every route, every Settings page: interactive items ≥ 36 dp, corners inside the circle, renders) |
| Draw = hit | `TestSetupDrawingMatchesWhatCanBeTapped`, `TestGestureArbitration`, `fx.tapItem` helpers locate items by the rectangle that is drawn |
| Gesture arena | `TestGestureTapIsNotADragAndDragIsNotATap`, `…LongPressSuppressesTap`, `…MovementAfterLongPressDoesNotStartDrag`, `…OwnerClaimsOnceAndCancelOnNoOwner`, `…WakeTouchIsSwallowed`, `…VelocityAndRest`, `…LostTouchIsCancelled` |
| Scroll and animation | `TestScrollerDragFlingAndLimits`, `TestScrollerGlideAndShrinkingContent`, `TestAnimatorUsesMonotonicTimeNotFrames`, `TestAnimatorInterruptReducedMotionAndFinish`, `TestAnimationsAdvanceOnTheMonotonicClockAndFinish`, `TestReducedMotionSkipsTransitions` |
| Navigation | `TestNavigationPagerShadeAndSheets`, `TestButtonsBackHomeAndLauncher`, `TestBackClosesModalBeforeScreen`, `TestNavigationStateAndAppsKeepRunning`, `TestLauncherOpensAppsAndKeepsTheirPlaces`, `TestGrid*`, `TestScrollerBouncesAtTheEnds`, `TestScreenOffReconcilesTransientState` |
| Quick Settings | `TestQuickSettingsTogglesAreReal` (reads state back from each service), `…TileOffStateIsNotColourOnly`, `…FailedToggleKeepsOldStateAndFlagsError`, `TestBrightnessSliderPersistsOnRelease`, `TestBatterySaverDoesNotOverwriteStoredBrightness`, `TestLongPressOnTileOpensItsSettings`, `TestPowerMenuConfirmsBeforeActing`, `TestTouchLockAndHardwareUnlock` |
| Settings | `TestSettingsPagesChangeRealState` (each control changes stored config) |
| Pair phone | `TestPairScreenFollowsTheWholeExchange`, `…DifferentEndsThePairing`, `…ComesUpWhenANumberIsReady`, `…IsInSettingsAndNamed` (rows and both languages), `…WindowRunsOutOnItsOwn`; the protocol itself in `pairing_protocol_test.go`, `pairing_gatt_test.go` and `TestAndroidPairsByComparingNumbers` (see `PAIRING.md`) |
| Notifications | `TestNotificationCenterActionsAndDismiss`, `TestNotificationBlockIsInTheMiddle`, `TestOpenedNotificationIsCentredOrScrollsToItsEnd`, `TestNotificationListStartsInTheMiddleAndEndsWithItsButtons`, `TestAppColoursAreStableAndReadable`, `TestDoNotDisturbKeepsAlertsButSilencesThem`; NIP-57 validation and de-duplication stay covered by the existing `notifications_test.go` (`TestNIP57Bolt11AndZapVerification` and others), unchanged |
| Crown | `TestCrownNormaliserDeadZoneDirectionAndRate`, `TestCrownScrollsOnlyWhenEnabledAndNeverNavigates` (off by default; never brightness, never navigation) |
| Flashlight and power | `TestFlashlightKeepsScreenLitAndRestoresBrightness` (restored on tap, home button and screen off; stored brightness never changed) |
| Frame loop | `TestRunLoopStaysIdleWhileScreenIsOff` (zero frames), `TestRunLoopIsQuietInTheAlwaysOnState` (zero redraws in 3 s), `TestShellConcurrencyUnderLoad` (input + render + config + bus, `-race`) |
| Always-on face | `TestAlwaysOnDimStateIsDarkAndHidesChrome` (peak channel ≤ ~39 %, under half the active brightness sum, no chrome) |
| Hostile input | `TestHostileTextNeverPanicsOrDrawsOutsideTheCircle` (control characters, emoji, CJK, RTL override, invalid UTF-8, 400-character words; every text scale, both languages, both sizes; no pixel outside the circle), `TestOutsideCircleDetectorSeesAStrayPixel` |
| Display | `TestConversionsMatchTheReferenceAndReuseTheBuffer`, `TestClearFillsEveryPixelForAnySize` |
| i18n | `TestUIStringsComplete` (every English key has Italian and vice versa) |
| First-boot setup | the `TestSetup…` set in `ui_setup_test.go` (unchanged behaviour, restyle pending) |
| Measure now | `hr_now_test.go`: `TestMeasureNowFollowsTheWindow`, `…IgnoresWindowsNobodyAskedFor`, `…GivesUpWhenTheWindowNeverStarts`, `…TellsTheVerdictOfTheWindow`, `TestFinishedWindowAnswersTheWaitingWearer`, `TestMeasureNowShowsInTheStatusLine`; gallery shots `tile-heart-{ready,measuring,no-wrist}`, `health-measure` |
| Screen stays lit after a press | `power_panel_test.go`: `TestButtonRightAfterResumeLeavesPanelLit` (failed on the code of v65), `TestActivityBeforeSleepCancelsIt`, `TestStepLightsADarkPanelOfAnActiveScreen` (both directions); `power_bench_test.go` for the sleep-floor bench |
| Auto sleep guard | `autosleep_guard_test.go`: the tile and the Settings switch ask before turning it off (cancel keeps it on, confirm turns it off, turning it on is immediate), it switches itself back on after an hour of the monotonic clock and the hour restarts, a stored "off" is reset at boot |
| Regression | face, SpellboundFx, AOD, Roadstr, notification, haptics and storage tests outside `ui_*` pass without changes. Two tests of the retired bitmap UI (`ui_shell_test.go`) were removed with it, and the baseline capture test was dropped after the baseline PNGs were committed |

## Screenshot gallery

`docs/ui/gallery/{456,408}/*.png`: 31 screens per size plus twelve accent
variants (four accent colours × Quick Settings, accent picker, launcher) (see [the gallery](ui/gallery/README.md)). They are
generated, not hand-edited, and the generator is a test so they cannot drift
from the code unnoticed — but nothing diffs them automatically: regenerate and
look.

## Not covered (be honest)

* **Real touch hardware.** Gestures are injected as event streams with
  synthetic timestamps. Slop, fling and edge-zone feel on the Novatek panel,
  and finger palm rejection, are untested.
* **Crown feel.** The crown profiles are guesses; the rotation events were
  verified on hardware earlier, the scroll feel was not.
* **Watch performance.** Only host benchmarks exist ([UI_PERFORMANCE](UI_PERFORMANCE.md)).
* **OLED appearance.** Colours are checked numerically, not on the panel.
* **Pixel-exact golden images.** Not used: anti-aliasing differs across
  toolchains. Layout and behaviour are asserted structurally instead.
* **Companion round trip.** Alerts come from the same bus events as before;
  the Android app was not re-run against the new shell.
