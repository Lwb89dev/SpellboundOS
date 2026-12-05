# SpellboundOS goal

Build a standalone Linux system for the Google Pixel Watch 3. SpellboundOS
owns the userspace and the watch interaction model. Start with Google's Linux
kernel for the board and use its supported bootloader unlock path.

1. Establish recovery and the stock restore path for the exact watch. Boot
   the minimal ARM64 userspace in RAM and prove an observable boot marker
   before deciding how to install persistently.
2. Bring up display, touch, crown, charging, suspend and a network path. Keep
   services small enough for a watch that spends most of its time asleep.
3. Make verified Nostr state central to the UI. Prioritize a glanceable
   Outkast-style feed, notifications, replies and reactions. Keep identity
   signing on a paired phone or another NIP-46 signer.
4. Show Roadstr community reports and votes via Nostr. Carry active navigation
   instructions separately over the paired phone link so a route stays local.
5. Demonstrate repeatable installation, stock recovery, and real-device
   reliability across reboots and use on battery.

The Amazfit Bip 6 target is paused pending a viable chipset unlock. The
existing RV32 prototype and Android companion capture the previous work.
[Pixel Watch 3 guide](pixel-watch3/README.md) · [Amazfit analysis](analysis/RE_STATUS.md)
