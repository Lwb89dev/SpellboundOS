"""Tests for the animated Nostr reaction cards (comment / like / zap) rendered
by the C watch UI compositor and driven over the encrypted companion link."""
import os
import tempfile
import unittest

from companion.cli import generate_nostr_screenshots
from companion.protocol import (
    NOTIFY_CAT_COMMENT,
    NOTIFY_CAT_LIKE,
    NOTIFY_CAT_ZAP,
)
from companion.simulator import SCREEN_NOTIFICATIONS, WatchSimulator


def _count_hue(rgb: bytes, pred) -> int:
    return sum(1 for i in range(0, len(rgb), 3)
               if pred(rgb[i], rgb[i + 1], rgb[i + 2]))


def _is_red(r, g, b):
    return r > 150 and g < 90 and b < 90


def _is_yellow(r, g, b):
    return r > 180 and g > 140 and b < 90


def _is_blue(r, g, b):
    return b > 150 and r < 110 and g > 90


class NostrUiTest(unittest.TestCase):
    def _play(self, category, amount_sats=0):
        sim = WatchSimulator()
        sim.establish_secure_link()
        acks = sim.send_nostr(1, 'Outkast', 'npub1q...', 'ciao da nostr',
                              category=category, amount_sats=amount_sats)
        self.assertTrue(sim.lib.sim_motor_active(), 'a reaction should buzz the motor')
        sim.lib.sim_set_screen(SCREEN_NOTIFICATIONS)
        sim.step(5)
        self.assertEqual(sim.lib.sim_current_screen(), SCREEN_NOTIFICATIONS)
        early = sim.capture_rgb888()
        for _ in range(16):
            sim.step(5)
        late = sim.capture_rgb888()
        return sim, early, late, acks

    def test_like_card_animates_a_red_heart(self):
        sim, early, late, _ = self._play(NOTIFY_CAT_LIKE)
        self.assertNotEqual(early, late, 'the like card must animate between frames')
        self.assertGreater(_count_hue(late, _is_red), 200, 'expected a red heart')

    def test_zap_card_animates_a_yellow_bolt(self):
        sim, early, late, _ = self._play(NOTIFY_CAT_ZAP, amount_sats=21000)
        self.assertNotEqual(early, late, 'the zap card must animate between frames')
        self.assertGreater(_count_hue(late, _is_yellow), 150, 'expected a yellow bolt')

    def test_comment_card_animates_a_blue_bubble(self):
        sim, early, late, _ = self._play(NOTIFY_CAT_COMMENT)
        self.assertNotEqual(early, late, 'the comment card must animate between frames')
        self.assertGreater(_count_hue(late, _is_blue), 500, 'expected a blue bubble')

    def test_generic_notification_is_not_animated(self):
        sim = WatchSimulator()
        sim.establish_secure_link()
        sim.send_notification(5, 'Signal', 'Marco', 'ci vediamo?')
        sim.lib.sim_set_screen(SCREEN_NOTIFICATIONS)
        sim.step(5)
        a = sim.capture_rgb888()
        for _ in range(16):
            sim.step(5)
        b = sim.capture_rgb888()
        self.assertEqual(a, b, 'a generic card must not animate')

    def test_settled_screenshots_render_distinct_cards(self):
        with tempfile.TemporaryDirectory() as tmp:
            files = generate_nostr_screenshots(tmp)
            self.assertEqual(len(files), 3)
            blobs = []
            for path in files:
                with open(path, 'rb') as f:
                    data = f.read()
                self.assertTrue(data.startswith(b'\x89PNG\r\n\x1a\n'), path)
                blobs.append(data)
            self.assertEqual(len(set(blobs)), 3, 'each reaction should look different')


if __name__ == '__main__':
    unittest.main()
