# mDNS Intercom

Make and answer calls between devices around your home from a desktop or mobile browser. The bridge advertises each connected browser as its own device over mDNS and exchanges signed announcements with the devices on your LAN.

It uses the same call protocol as [TECHO5](https://github.com/HuskerMinion/techo5) devices, so it can call them and they can call it.

[![Animated preview: calling a phone from a desktop browser, broadcasting to every device or through an AI agent, and call and broadcast notifications on a locked phone](docs/intro-preview.webp)](docs/intro.mp4)

[Watch the video with sound](docs/intro.mp4) (38 seconds)

## Run it on your home network

On Unraid, install it from Community Apps instead. See [Unraid](#unraid).

1. Pick a host that is always on. The host and all of your devices must be on the same local network, with mDNS (multicast DNS) allowed between them. Guest networks, separate VLANs and Wi-Fi client isolation often block it. Install Go 1.26 or newer and Node.js 22 or newer on the host, or use the included `docker-compose.yml`, which builds everything in Docker.
2. Copy `config.example.json` to `config.json`. Set `name` to a device name to use when the type of device is unknown, and `lan_ip` to the host's LAN IPv4 address, or leave it empty to detect it at each start. Set `channel` to the house word your devices already share, if they have one. Leave `channel` and `access_code` empty to have random ones created on the first start. See [Channels](#channels). Update the devices to a firmware version that sends signed announcements.
3. Configure browser HTTPS. For direct HTTPS, point `tls_cert` and `tls_key` at a certificate and key for the host name or address you will open on your phone. The phone must trust that certificate. If neither file exists, the bridge creates a self-signed certificate. Browsers warn about it, and notifications and installing the page need a trusted one. If you already have an HTTPS reverse proxy, clear both TLS fields, set `web_listen` to `127.0.0.1:8443`, and proxy the site and its `/socket` WebSocket to that address with the public `Host` header preserved. Keep the service on your private network. Browser microphone capture requires a secure context. [MDN microphone permission requirements](https://developer.mozilla.org/en-US/docs/Web/API/MediaDevices/getUserMedia)
4. From this folder, build and start the bridge.

   ```sh
   chmod 600 config.json
   (cd ui && npm ci && npm run build)
   go build -o mdns-intercom .
   ./mdns-intercom -config config.json
   ```

5. Open the HTTPS address and enter the browser access code. For direct HTTPS the default browser port is `8443`. Accept microphone access when placing or answering the first call or when recording a broadcast.

Each connected browser has its own TCP port on the bridge, from `8181` to `8190` by default. They count up from `lan_port`, and the bridge skips any that are in use. If you use a host firewall, allow these ports from the devices and allow mDNS between the bridge and the devices on UDP port `5353`. The devices refresh their device list periodically, so a newly connected browser can take a couple of minutes to appear. If the browser misses a device, use **Refresh** or add it to `peers` in the config. Static peers help browser-to-device connections. The device still needs to discover the bridge over mDNS to call it from its device list.

```json
"peers": [
  {"name": "Kitchen", "ip": "192.168.1.31", "port": 8181},
  {"name": "Office", "ip": "192.168.1.32", "announce_only": true}
]
```

With Docker, the config folder must be writable by the container's user, `99:100`, so the bridge can save what it creates. If there is no `config.json` at all, the bridge creates one that only accepts browsers on the host itself, so set `web_listen` and the TLS files before using it from another device, or set `INTERCOM_WEB_PORT`.

These environment variables override `config.json` and are not saved in it: `INTERCOM_ACCESS_CODE`, `INTERCOM_CHANNEL`, `INTERCOM_LAN_IP`, `INTERCOM_LAN_PORT` and `INTERCOM_WEB_PORT`. The web port accepts browsers from your whole network, over HTTPS.

## Unraid

mDNS Intercom is in Community Apps.

1. On the **Apps** tab, search for **mdns-intercom** and select **Install**.
2. Set an access code of at least 16 characters, and your channel if your devices already share one. Select **Apply**.
3. Open the WebUI at `https://your-server-ip:8443`, accept the certificate warning and enter the access code. If you left it blank, find it with `cat /mnt/user/appdata/mdns-intercom/config.json`.

For phones, use a reverse proxy with a trusted certificate: notifications and the installed app need one. Point the proxy at `https://your-server-ip:8443`, turn on WebSocket support, and let it accept the self-signed certificate.

## Android app

The Android app in [`android/`](android/README.md) works without a server. The phone is an intercom device by itself, and calls ring on it while the app is closed or the phone is locked.

1. On the phone, download [mdns-intercom.apk](https://github.com/ericgla/mdns-intercom/releases/latest/download/mdns-intercom.apk) and open it. Android asks you to allow installs from your browser. It needs Android 8 or later.
2. Enter the channel that your other devices use, or create one, and select **Go online**. Allow the microphone and notifications.
3. Open the menu and allow the app to run in the background, so that Android does not put it to sleep.

It works on Wi-Fi only. The phone stays online, also after it restarts, until you select its name at the top of the page.

The app does not update itself. To update, install the newer APK over it, which keeps your settings. To build it yourself, see [android/README.md](android/README.md).

## Channels

A channel works like one on a CB radio: devices on the same channel can call and broadcast to each other. Browsers on another channel are left out of the device list. Other devices do not advertise their channel, so they always appear, but they refuse calls and broadcasts from another channel. After one refuses a broadcast, the app says so and marks it **different channel** in the list for an hour.

Unlike CB, a channel is private. Its name is a shared secret that encrypts calls and signs broadcasts, and it is never sent over the network. Anyone on your network who guesses it can join, so use a long random one.

TECHO5 devices call this setting the **House word**. It is on each device's setup page, under **Voice**.

If `channel` is empty when the bridge starts, it creates a random one, such as `k7mf-q2xd-9rtw-h4bn`, and saves it in `config.json`. It never changes a channel that is already set.

- **Your devices have no house word yet:** start the bridge, copy `channel` from `config.json`, and enter it as the house word on each device.
- **Your devices already share a house word:** put it in `channel` before you start the bridge.
- **To change the default channel:** enter the new one in `config.json` and on every device, then restart the bridge.
- **To switch one browser to another channel:** open the menu at the top right and enter the channel. The browser remembers it, and other browsers are not affected. Leave it blank to return to the default. Each browser's channel applies to its calls and broadcasts in both directions.

It must match exactly on every device, including capitals and hyphens. It is separate from `access_code`, which signs a browser in to this app.

## Using the intercom

- The first time a browser signs in, it suggests a device name based on the type of device, such as `iPhone` or `Linux PC`. Browsers do not reveal the device's own name. Open the menu at the top right to change it. Devices show the name in their device list, on calls and on broadcasts. The browser remembers it and applies it each time it connects. Devices can take a couple of minutes to list a new name.
- If another device already uses a name, the bridge adds a number, such as `iPhone 2`. It checks whenever a browser connects, renames itself, switches channels or refreshes the device list. The check covers every device on the network, whatever its channel.
- To sign in on a phone, open the menu on a device that is signed in, select **Show QR code** and scan it with the phone's camera, or with **Scan QR code** on the page's sign-in screen. You can also open `https://your-host/#code=ACCESS_CODE`. The code follows a `#`, so browsers do not send it to the server, and the page removes it from the address bar. Other browsers stay connected. Treat them like the access code itself.
- To install it on a phone, open the site in the browser, then choose **Share** and **Add to Home Screen** on an iPhone, or **Install app** in the Chrome menu on Android. On an iPhone, the installed app does not share the browser's sign-in, so use **Scan QR code** once more inside it.
- The same menu sets the theme: your system setting, light or dark. Each browser remembers its own choice.
- The list of online devices updates every 15 seconds. Browsers using this app are marked **(Browser)** and all others **(Device)**. Browsers that connect or disconnect show up within a few seconds. Another device that goes offline can stay listed for about 30 seconds.
- Select **Call** next to a device. Answer on the device, speak in both directions, then end the call from either side. To call the browser, select the browser's name on the device and tap **Answer** in the browser.
- Select **Record** for a voice broadcast of up to 15 seconds. You can include a short text caption. A text-only broadcast uses the device's native announcement behavior, which shows text on displays and plays the announcement chime. The device's quiet hours still apply.
- Broadcasts go to all devices unless you choose one under **Send to**. The choice returns to **All devices** after each delivery.
- Broadcasts from other devices appear at the top of the page and under **Received broadcasts** while you are connected. Each shows when it arrived, and the trash can removes it from the list. The latest eight are kept until you disconnect. Incoming voice plays right away, even in an iPhone's silent mode, unless you are on a call or recording. Browsers block sound until you click or tap the page once after opening it, so a recording that arrives before that plays at your first click. **Play** replays an available clip.
- Up to 10 browsers can be connected at once. Each is a separate device with its own name, channel and calls, and they can call each other. Opening the page in a second tab moves the intercom to that tab. Select the device name at the top of the page to disconnect.
- After the bridge is updated, open pages reload by themselves once they are idle. If a page can't, it shows **Refresh now**. The version is at the bottom of the menu: the date and ID of the commit it was built from.
- With Docker, the version is the build date unless you set it: `VERSION=$(git show -s --date=format:%Y.%m.%d --format=%cd-%h) docker compose build`.

## Notifications while the page is closed

Without notifications, a browser is only online while its page is connected. To get calls and broadcasts when the page is closed or the phone is locked, open the menu and turn on **Notifications**. On an iPhone or iPad (iOS 16.4 or newer), add the page to the Home Screen first and open it from there.

- The browser then stays in the device lists, marked **(Browser, away)**. Tap the notification to open the page, then select **Answer**. Calls ring for 55 seconds, and the notification repeats every 10 seconds until then.
- Unanswered calls appear under **Missed calls**, and as a notification if the page was not in view. The list stays until you clear it.
- Broadcasts show their sender and text. Open the page to hear a recording. The bridge keeps the latest eight in memory until the page receives them, so restarting the bridge loses them.
- Notifications go through the browser maker's service, such as Apple's, Google's or Mozilla's, so the bridge needs outgoing internet access. Their contents, including names and messages, are encrypted for your browser. The calls themselves never leave your network or VPN.
- The bridge keeps its notification keys, subscriptions and missed calls in `push.json` next to `config.json`. Treat that file as a secret. A browser that has not connected for 30 days is removed.

## Broadcasts from an AI agent

The skill in [`skills/intercom-broadcast`](skills/intercom-broadcast/SKILL.md) teaches an agent such as Claude Code to broadcast to one device or all of them, as generated speech, text or both. For example, ask it to "tell the kitchen that dinner is ready", or to announce when a long task finishes. It sends straight to the devices, so the agent does not need the access code.

1. Clone this repository on the computer that runs the agent, on the same network as your devices.
2. Link the skill into the agent's skills folder. For Claude Code, run this from the repository:

   ```sh
   mkdir -p ~/.claude/skills
   ln -s "$PWD/skills/intercom-broadcast" ~/.claude/skills/
   ```

3. Create its settings file and check it, as described in [`SETUP.md`](skills/intercom-broadcast/SETUP.md). Speech needs a text-to-speech service. Without one, the skill sends text only.

The link keeps the skill up to date when you pull. The settings file holds or points to your channel, so keep it private.

## Away from home

The page reconnects by itself after it loses the bridge, for example when a phone moves between Wi-Fi and a cellular network. Once a browser has connected, the page also opens without the bridge and waits for it. A call in progress ends when the connection is lost.

To use the intercom away from home, connect to your home network with a VPN. The phone must be able to resolve and reach the page's address through it. The VPN does not need to carry mDNS, because the bridge does the discovery. Do not expose the bridge to the internet.

## License

[MIT](LICENSE). The Noise transport in `sealed/` comes from v1.2.2 of the device firmware linked above and keeps its own MIT license, in `sealed/LICENSE`.
