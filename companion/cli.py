"""CLI tool for the desktop SpellboundOS Watch Simulator."""
import argparse
import os

from companion.protocol import (
    NOTIFY_CAT_COMMENT,
    NOTIFY_CAT_LIKE,
    NOTIFY_CAT_ZAP,
    CallState,
)
from companion.simulator import (
    KEY_SHORT_CLICK,
    SCREEN_NOTIFICATIONS,
    SCREEN_QUICK_SETTINGS,
    SCREEN_WATCHFACE,
    WatchSimulator,
)


def generate_demo_screenshots(out_dir: str) -> list[str]:
    os.makedirs(out_dir, exist_ok=True)
    sim = WatchSimulator()
    sim.establish_secure_link()
    sim.sync_time(1795255200, tz_offset_min=60)
    sim.lib.sim_inject_battery(82, True)
    sim.lib.sim_inject_hr(71)
    sim.lib.sim_inject_als(450)
    sim.simulate_walk(6)
    sim.send_notification(10, 'Signal', 'Marco', 'Ci vediamo alle 18?', actions=['OK', 'Arrivo'])
    sim.lib.sim_set_screen(SCREEN_WATCHFACE)
    sim.step(10)

    outputs: list[str] = []

    p1 = os.path.join(out_dir, '01_watchface.png')
    sim.save_png(p1)
    outputs.append(p1)

    sim.press_key(KEY_SHORT_CLICK, 0)
    sim.step(10)
    p2 = os.path.join(out_dir, '02_notifications.png')
    sim.save_png(p2)
    outputs.append(p2)

    sim.send_roadstr('Rotonda tra 350 m', 'Prendi la 2a uscita su Via Emilia (Arrivo 9 min)')
    sim.step(10)
    p3 = os.path.join(out_dir, '03_roadstr_nav.png')
    sim.save_png(p3)
    outputs.append(p3)

    sim.send_call(CallState.RINGING, 'Elena', '+39 340 123456')
    sim.step(10)
    p4 = os.path.join(out_dir, '04_incoming_call.png')
    sim.save_png(p4)
    outputs.append(p4)

    sim.send_call(CallState.IDLE)
    sim.lib.sim_set_screen(SCREEN_QUICK_SETTINGS)
    sim.step(10)
    p5 = os.path.join(out_dir, '05_quick_settings.png')
    sim.save_png(p5)
    outputs.append(p5)

    sim.lib.sim_set_screen(SCREEN_WATCHFACE)
    sim.lib.sim_set_aod(True)
    sim.step(10)
    p6 = os.path.join(out_dir, '06_aod.png')
    sim.save_png(p6)
    outputs.append(p6)

    return outputs


# Focus reactions: (name prefix, source app, category, summary, zap sats, who).
NOSTR_REACTIONS = [
    ('like', 'Mialuna', NOTIFY_CAT_LIKE, 'satoshi liked your note', 0, 'npub1q...j0lv'),
    ('zap', 'Outkast', NOTIFY_CAT_ZAP, 'keep building', 21000, 'npub1q...z4p'),
    ('comment', 'Outkast', NOTIFY_CAT_COMMENT, 'love this, ci sto!', 0, 'npub1q...c0m'),
]


def generate_nostr_animations(out_dir: str, frames: int = 18) -> list[str]:
    """Render the entrance animation of each Nostr reaction card (comment, like,
    zap) as a sequence of PNG frames, focused on Outkast and Mialuna."""
    os.makedirs(out_dir, exist_ok=True)
    outputs: list[str] = []
    for i, (prefix, source, category, summary, sats, who) in enumerate(NOSTR_REACTIONS):
        sim = WatchSimulator()
        sim.establish_secure_link()
        sim.sync_time(1795255200, tz_offset_min=60)
        sim.send_nostr(200 + i, source, who, summary, category=category, amount_sats=sats)
        sim.lib.sim_set_screen(SCREEN_NOTIFICATIONS)
        outputs.extend(sim.capture_animation(out_dir, prefix, frames=frames))
    return outputs


def generate_nostr_screenshots(out_dir: str) -> list[str]:
    """Render one settled PNG per Nostr reaction card into out_dir, numbered to
    follow the six demo screens."""
    os.makedirs(out_dir, exist_ok=True)
    outputs: list[str] = []
    names = ['07_nostr_like', '08_nostr_zap', '09_nostr_comment']
    for i, (_prefix, source, category, summary, sats, who) in enumerate(NOSTR_REACTIONS):
        sim = WatchSimulator()
        sim.establish_secure_link()
        sim.sync_time(1795255200, tz_offset_min=60)
        sim.send_nostr(200 + i, source, who, summary, category=category, amount_sats=sats)
        sim.lib.sim_set_screen(SCREEN_NOTIFICATIONS)
        for _ in range(20):  # let the entrance animation settle on its final frame
            sim.step(5)
        path = os.path.join(out_dir, names[i] + '.png')
        sim.save_png(path)
        outputs.append(path)
    return outputs


def main() -> None:
    parser = argparse.ArgumentParser(description='SpellboundOS Desktop Watch Simulator')
    parser.add_argument('--demo-dir', help='Render all 6 watch screens as PNGs into directory')
    parser.add_argument('--nostr-dir', help='Render Nostr like/zap/comment animation frames into directory')
    parser.add_argument('--shell', help='Execute a SpellboundOS shell command and print output')
    args = parser.parse_args()

    if args.demo_dir:
        files = generate_demo_screenshots(args.demo_dir)
        files += generate_nostr_screenshots(args.demo_dir)
        for f in files:
            print(f'rendered: {f}')
    elif args.nostr_dir:
        files = generate_nostr_animations(args.nostr_dir)
        for f in files:
            print(f'rendered: {f}')
    elif args.shell:
        sim = WatchSimulator()
        print(sim.shell(args.shell), end='')
    else:
        parser.print_help()


if __name__ == '__main__':
    main()
