# Heart alerts

SpellboundOS warns the wearer about three things the Pixel Watch 3 can see
with its optical sensor: an **irregular rhythm** that keeps coming back (as in
atrial fibrillation), a **heart rate that stays high** while the wearer is
still, and one that **stays low**. None of them is a diagnosis, and every
alert says so and says when to call emergency services.

The rule behind all three: **one window is never enough.** A single
measurement can be spoiled by a knock, a loose strap or a few extra beats, so
each alert needs several windows that agree, spread over time. After a
suspicious window the next one comes sooner, so a real problem is confirmed in
about half an hour and a fluke is dropped as soon as a clean window follows.

Code: `pixel-watch3/heart_rhythm.go` (analysis of one window),
`pixel-watch3/heart_alerts.go` (confirmation, alerts, state),
`pixel-watch3/hr_monitor.go` (`finishHRWindow` wires them in). Tests:
`heart_rhythm_test.go`, `heart_alerts_test.go`. Console: `sensors rhythm`,
and every window's line in `sensors hr-log` ends with its rhythm verdict.

## What a wrist can and cannot detect

| Condition | From a wrist PPG? | On SpellboundOS |
| --- | --- | --- |
| Atrial fibrillation (irregularly irregular pulse) | Yes, at rest: the published watch features detect it from beat-to-beat intervals | Irregular rhythm alert |
| Sustained tachycardia at rest (fever, bleeding, thyroid, SVT, AF with fast response) | Yes: the heart rate itself | High heart rate alert |
| Sustained bradycardia (heart block, sick sinus, drugs) | Yes, the heart rate itself | Low heart rate alert |
| Isolated extra beats (PAC/PVC), bigeminy | Partly: they show as a short interval and a long one | Recognised and taken out; counted (`ectopic=` in the log), never alerted |
| Pauses | Not reliably: a pause and a dropped beat look alike on PPG | Counted (`gaps=`), never alerted |
| Heart attack, ST changes, QT | **No**: these need an ECG; a pulse can be normal during a heart attack | Not detected, and the settings say so |
| Loss of pulse (cardiac arrest) | Yes with continuous PPG and motion (Google's own feature on this watch) | Not possible: SpellboundOS measures in windows, not continuously |

## One window: the rhythm of a "tachogram"

A heart-rate window is 45 s of raw PPG at 25 Hz (30 s for "Measure now"). The
analysis runs only if the window found a wrist and the wearer was still
(at most 2 steps and no wrist gesture during it): motion makes any pulse look
irregular, and the published features also analyse only at rest.

1. **Channel.** The PPG channel the rate estimator picked most often; the two
   ambient-light channels are never used.
2. **Beats.** The baseline is taken off (1.5 s centred mean) and each beat is
   placed at the steepest point of its upstroke, the most robust timing point
   of a PPG pulse. A parabola through the slope peak places it between
   samples: at 20–25 Hz this keeps the interval error to a few milliseconds
   (Béres et al.; Choi et al. recommend at least 25 Hz for pulse-rate
   variability), far below the 100 ms and more by which intervals differ in
   atrial fibrillation. The polarity of the channel is found from the data.
3. **Shape check.** Every beat is compared with the median beat of the
   window (upstroke and peak, correlation ≥ 0.80, size 0.3–3× the median).
   A beat that fails leaves a gap; it never becomes an "irregular" interval.
   A window needs 80% of its beats to match, 30 usable intervals and 70% of
   its time covered, or it is **unreadable** and says nothing.
4. **Extra beats.** A short interval (under 0.8× the local median) followed by
   a long one (over 1.1×) is a premature beat and its pause. The pair is
   taken out. Frequent premature contractions are the main cause of false
   atrial-fibrillation alarms on the wrist (DoubleCheck-AF; Bashar et al.),
   so this happens before anything is measured.
5. **Irregularity.** On what is left, all of these must hold:
   - normalised RMSSD ≥ 0.10 (successive differences over the mean interval);
   - Shannon entropy of the intervals ≥ 0.60 (16 bins, normalised);
   - lag-1 correlation of the intervals ≤ 0.35: in fibrillation each interval
     is unrelated to the one before, while a large sinus arrhythmia (young
     people breathing slowly) is smooth and strongly correlated;
   - turning point ratio between 0.40 and 0.85 (rules out alternating
     patterns; over 30–60 beats it is too noisy to do more);
   - mean rate 40–180 bpm.
   nRMSSD, entropy and turning points follow Dash et al. (2009), the classic
   detector built on these three; the lag-1 test replaces the narrow
   turning-point band, which over a 45 s window misses too many fibrillation
   windows.

Simulated windows (synthetic wrist PPG, 25 Hz, noise and drift; 1000 per
kind, `heart_rhythm_test.go` keeps 40–60 of each as regression tests):

| Kind | Called irregular |
| --- | --- |
| Atrial fibrillation (intervals 0.40–1.20 s at random) | 93.4% |
| Sinus rhythm 50–90 bpm | 0.6% |
| Sinus arrhythmia (±8% with breathing) | 0.1% |
| An extra beat every 5 beats | 0.2% |
| Noise without a pulse, weak pulse, knocks | 0 of 40 each |

These are simulations, not people. The real rate of false windows will be
higher, which is what the confirmation below is for. Real PPG of the owner at
rest will be checked in `sensors hr-log` before trusting the numbers.

## Confirmation: the irregular rhythm alert

Modelled on the two features with published results:

- Apple's Irregular Rhythm Notification (FDA De Novo DEN180042): a notification
  only after 5 of 6 sequential tachograms are irregular, within 48 hours,
  with tachograms collected more often after an irregular one.
- The Fitbit Heart Study (Lubitz et al., Circulation 2022, 455,699 people):
  11 consecutive irregular 5-minute windows, i.e. at least 30 minutes of
  irregular rhythm; positive predictive value 98.2% for AF on a later ECG
  patch, at the price of a lower sensitivity (about 68%).

SpellboundOS: an irregular window starts a confirmation, and the next windows
come every 7.5 minutes instead of 15. The alert comes when **5 of the last 6
readable windows are irregular and the irregular ones span at least 30
minutes**. Unreadable windows do not count either way. Two readable windows
that are not irregular end the confirmation; so do 48 hours or 24 windows
without a verdict. After an alert, no other rhythm alert for 24 hours.

## High and low heart rate

A window counts when its heart rate passed the usual checks (enough
estimates, good quality, estimates that agree), the wearer was still, and no
workout runs. The alert comes after **3 such windows beyond the limit over at
least 10 minutes**, as the Apple Watch's "above/below N bpm for 10 minutes",
with fewer than 150 steps over the whole confirmation (at rest). A clean
window inside the limit, or one while moving, ends it. After an alert, the
same alert waits 4 hours. Limits: high 100–150 bpm (default 120), low
30–50 bpm (default 40), or off.

## How the wearer is told

The alert goes into the notification centre and pops up with a strong buzz
and the screen on, **also in Do Not Disturb**. The text says what was seen,
that it is not a diagnosis, and to call 112 (emergency services in English)
with chest pain, shortness of breath, fainting or sudden weakness. Settings →
Sensors has the three switches and a note on what the alerts cannot do. The
Health app shows the latest rhythm verdict and the count over 48 hours.

## The beating heart

While a window runs (every 15 minutes, or "Measure now") a red heart beats on
the heart tile, in the Health app and on the face's heart complication, at
the rate being measured (grey and slow while the wrist is being searched).
The hub hands the PPG over in bursts every 3.8 s, so the heart follows the
latest estimate of the rate, not each beat live: the beats on screen run at
the wearer's pace, a few seconds behind. It draws at 30 frames a second only
while the screen is on and the heart is visible.

## Not verified on the watch

Everything above runs on synthetic signals only. Before the alerts are
trusted: windows from the owner's wrist at rest must come out "regular" in
`sensors hr-log` (and the share of unreadable ones must be known), and the
beat timing should be compared once with a chest strap or an ECG.

## Sources

- FDA De Novo DEN180042, Irregular Rhythm Notification Feature:
  https://www.accessdata.fda.gov/cdrh_docs/reviews/DEN180042.pdf
- Apple, Using Apple Watch for Arrhythmia Detection (2020):
  https://www.apple.com/healthcare/docs/site/Apple_Watch_Arrhythmia_Detection.pdf
- Lubitz SA et al., Detection of Atrial Fibrillation in a Large Population
  Using Wearable Devices: The Fitbit Heart Study, Circulation 2022;146:1415–1424:
  https://pmc.ncbi.nlm.nih.gov/articles/PMC9640290
- Dash S, Chon KH et al., Automatic real time detection of atrial fibrillation,
  Ann Biomed Eng 2009 (nRMSSD, Shannon entropy, turning point ratio).
- Bashar SK et al., Atrial fibrillation detection from wrist PPG signals using
  smartwatches, Sci Rep 2019 (ectopic and bigeminy suppression):
  https://pmc.ncbi.nlm.nih.gov/articles/PMC6803677
- DoubleCheck-AF, false positives from frequent premature contractions:
  https://pmc.ncbi.nlm.nih.gov/articles/PMC9019128
- Sampling rate and interpolation of PPG beat-to-beat intervals:
  https://pmc.ncbi.nlm.nih.gov/articles/PMC8877143 and
  https://arxiv.org/abs/2202.13651
- Shah K et al., Automated loss of pulse detection on a consumer smartwatch,
  Nature 642 (2025): https://www.nature.com/articles/s41586-025-08810-9
- Low and high heart rate notifications that led to treatment (news, not
  studies): https://www.macrumors.com/2021/11/27/apple-watch-lifesaving-heart-alerts/
