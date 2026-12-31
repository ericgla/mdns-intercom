# Set up the broadcast skill

The computer that runs the agent must be on the same network as the devices. It needs Python 3.10 or newer, `avahi-browse` (package `avahi` or `avahi-utils`, so Linux only) and, for speech, `ffmpeg`.

Create `~/.config/intercom-broadcast/settings.json`, readable only by you (`chmod 600`):

```json
{
  "config": "~/mdns-intercom/config.json",
  "tts_url": "http://192.168.1.20:8092/v1/audio/speech"
}
```

| Setting | Meaning |
|---|---|
| `config` | The intercom's `config.json`, to read the channel from. |
| `channel` | The channel itself, if that file is on another computer. |
| `tts_url` | A speech service with an OpenAI-style `/v1/audio/speech` address that needs no API key, such as a Kokoro or `edge-tts` server. Leave it out to send only text. |
| `tts_voice`, `tts_model` | Optional, for that service. |

Check it without sending anything:

```sh
python3 scripts/broadcast.py --all --dry-run "Testing."
```
