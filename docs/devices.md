# Speakers, TVs and Cast devices

Roadmap S7. HEMB finds the players in a home (Cast speakers and TVs, DLNA renderers, Sonos, smart TVs, AirPlay
speakers) and makes them players in Home Assistant, where Music Assistant and voice can use them.

## How it works

**Home Assistant finds them first.** HA already watches the network by zeroconf (mDNS) and SSDP, and for each new
device it keeps a card under *Settings > Devices & services > Discovered*. HEMB reads that list with HA's own
websocket command `config_entries/flow/progress` and presses *Configure* on a card through HA's REST flow API
(`GET`/`POST /api/config/config_entries/flow/<id>`), the same thing the button does. HA checks the device itself.
No custom discovery code runs for this part.

- A card that asks only "set up this device?" (Google Cast, DLNA, Sonos, Roku...) is added in one step.
- A card that needs someone at the device (accept on an LG or Samsung TV, read a PIN off a Sony, Android, Vizio,
  Philips or Apple TV) is **left in HA** and HEMB says what to do. It never removes a card HA made.
- *Ignore* does what HA's Ignore button does (`config_entries/ignore_flow`); HA's Ignored list brings it back.

**HEMB listens itself only when asked.** `hemb devices --listen` and the Devices tab's *Look on my networks too*
button send mDNS and SSDP questions:

- only on networks the person listed in setup (or named on the command line), out of this machine's adapter on
  that network (`IP_MULTICAST_IF`); answers from anywhere else are dropped;
- mDNS: one PTR question per service type, sent from an ordinary port (an RFC 6762 "legacy unicast" query), so
  devices answer HEMB directly and HEMB never shares port 5353 with avahi or HA;
- SSDP: one M-SEARCH per search target; the UPnP description is read only from the device that answered;
- each device is named by what it says about itself: the Cast TXT record (`fn`, `md`), AirPlay's instance name,
  the UPnP description (`friendlyName`, `manufacturer`, `modelName`). An open port never identifies anything.

This is for when HA can't see a device (it's on another network or VLAN, or HA runs without host networking): the
list then says "Home Assistant can't see it". mDNS and SSDP don't cross VLANs; an mDNS reflector on the router is
the fix, and that's the person's network to change, not HEMB's.

## What it knows

[catalog/devices/integrations.json](../catalog/devices/integrations.json) is the data: for each kind of device, the
HA integration (`domain`), its mDNS service types and SSDP targets (copied from HA's own manifests,
`homeassistant/generated/zeroconf.py` and `ssdp.py`, checked against HA 2026.2), what pairing needs, and the Music
Assistant player provider that plays it. `one_entry` marks integrations whose single entry adds every such device
(Google Cast, Sonos, HEOS). Adding a kind of device is a data change; `go test ./catalog` validates it.

Music Assistant finds Cast, DLNA, Sonos and AirPlay players with its own providers once they're enabled; any player
that's in HA reaches MA through MA's "Home Assistant players" provider. The list says which provider fits. Enabling
MA providers from HEMB is not done yet (their settings need checking against a real MA first).

## Using it

```
hemb devices                      the list: what HA found, and what's already a player
hemb devices --listen             also ask the listed networks (or: hemb devices --listen 192.168.1.0/24)
hemb devices add 2                press Configure on card 2 and share the new player with the voice assistant
hemb devices add all              every card that needs nobody at the device
hemb devices ignore 3             HA stops offering it
```

The dashboard's **Devices** tab shows the same list with an *Add to Home Assistant* button per card. The Overview
shows what's waiting by itself under **Found on your network** (read from HA when the page opens and every five
minutes); *Not now* hides a device there, in that browser only.

**Adding also shares.** After Configure, HEMB waits up to 15 seconds for the device's media player and shares it with
Assist, so voice can use it. Only players that are new are shared: one that was there before keeps the choice made on
HA's *Voice assistants > Expose* page. A TV finished in HA itself (a PIN) follows HA's own setting for new entities.

Tested end to end against Home Assistant 2026.11.2 in Docker (host networking) with a fake Cast speaker (mDNS) and
a fake DLNA TV (SSDP and a UPnP description): HA made both cards, `hemb devices add all` added them as the
`cast` and `dlna_dmr` entries, and `--listen` then showed both as players. Gotcha found there: until HA's onboarding
is finished, the Cast integration adds discovered devices by itself without a card.

## Still open

- Not tried on the real home network yet (the home test is on hold).
- Enabling Music Assistant player providers.
- The setup wizard doesn't show the list yet; it lives on the dashboard.
