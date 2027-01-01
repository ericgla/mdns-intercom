# Changelog

## 1.1.0 (2027-01-01)

### Added

- A native Android app that works without a server. The phone or tablet is an intercom device by itself, and calls ring while the app is closed or the screen is locked. Download `mdns-intercom.apk` from the [release page](https://github.com/ericgla/mdns-intercom/releases/latest).

## 1.0.2 (2026-12-31)

### Fixed

- The server could crash and restart several times when a browser reconnected within seconds of a start. This affected 1.0.1 only.

## 1.0.1 (2026-12-31)

### Added

- A device that refuses a broadcast because of its channel is marked **different channel** in the device list for an hour. The mark goes away sooner if a broadcast gets through or you switch channels.

### Changed

- After a broadcast, devices on a different channel are named separately from devices that are unavailable.
- Browsers on different channels no longer see each other in the device list. Other devices do not advertise their channel, so they always appear.

## 1.0.0 (2026-12-31)

- First release, with a Docker image and a template for Unraid Community Apps.
