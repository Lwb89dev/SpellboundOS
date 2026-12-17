# The small map under the directions

During a trip guided by the Roadstr app on the phone, the road screen shows the surroundings as a map turned in the direction of travel,
with the next manoeuvre, the street and what is left of the trip over it. Roadstr has the route and the streets; SpellboundFit carries
them; the watch only draws.

## Path

1. The road screen comes on (it opens by itself when a trip starts). The watch sends `0x32` and repeats it every 10 s while it stays.
2. SpellboundFit (`RoadstrMapLink.java`) asks Roadstr's provider once a second, every 3 s when there is nothing to show. It stops when the
   watch says so, when the link drops, or 25 s after the last request.
3. A new map goes to the watch as a chunk transfer, the position as one frame. A map covers several hundred metres, so the first is rare.
4. Without a map, or with a position older than 20 s, the watch shows the plain directions as before. These still come from Roadstr's
   notification, so they work with the map turned off.

The map must be turned on in Roadstr: Settings → Watch. It needs a Roadstr version that has that setting.

## Messages

Little-endian, inside the encrypted session.

| Type | Direction | Payload |
|---|---|---|
| `0x32` map wanted | watch → phone | `u8` 1 = on screen, 0 = gone; `u8` 1 = the watch holds a scene; `u16` its id |
| `0x33` position | phone → watch | 16 bytes from Roadstr, unchanged. ACK, or NACK if the watch does not hold that scene: the phone then sends it again |
| chunk kind `0x26` | phone → watch | a scene from Roadstr, unchanged; at most 8 KiB |

The bytes of scene and position are in Roadstr's `docs/WATCH_MAP.md`. `nav_map_test.go` pins the same example as Roadstr's tests.
The watch checks every length, coordinate and scale, and skips kinds of line it does not know.

## Privacy and battery

- The watch gets metres around an unnamed point, no coordinates. Phone and watch keep nothing on disk and log no position.
- Nothing is sent while the screen is off or shows something else. A look at the map keeps the screen on for 12 s.
- The streets are requested by Roadstr, from its usual Overpass servers; SpellboundFit makes no network request for the map.
