#!/usr/bin/env python3
"""Send a broadcast to TECHO5 and mDNS Intercom devices. Needs avahi-browse, and ffmpeg for speech."""
import argparse, hashlib, hmac, http.client, json, os, re, secrets, subprocess, sys, time, urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from urllib.parse import quote_plus

SETTINGS = Path(os.environ.get("INTERCOM_SETTINGS", "~/.config/intercom-broadcast/settings.json")).expanduser()
MAX_TEXT, MAX_SECONDS, RATE = 160, 20, 16000


def fail(message):
    sys.exit("Nothing was sent. " + message)


def load_settings():
    try:
        settings = json.loads(SETTINGS.read_text())
        if settings.get("config"):
            settings["channel"] = json.loads(Path(settings["config"]).expanduser().read_text())["channel"]
    except (OSError, ValueError, KeyError) as error:
        fail(f"Could not read {SETTINGS} or the config file it names: {type(error).__name__}")
    if not settings.get("channel"):
        fail(f"Set config or channel in {SETTINGS}.")
    return settings


def devices():
    """Names and addresses of the devices online now."""
    command = ["avahi-browse", "-rpt", "_techo5._tcp"]
    try:
        out = subprocess.run(command, capture_output=True, timeout=6).stdout
    except subprocess.TimeoutExpired as slow:  # entries of devices that left can hold it up
        out = slow.stdout or b""
    except FileNotFoundError:
        fail("avahi-browse is not installed.")
    found = {}
    for line in out.decode(errors="replace").splitlines():
        field = line.split(";")
        if len(field) < 9 or field[0] != "=" or field[2] != "IPv4" or ":" in field[7]:
            continue
        raw = re.sub(rb"\\(\d{3}|.)", lambda m: bytes([int(m[1])]) if len(m[1]) == 3 else m[1], field[3].encode())
        found[raw.decode(errors="replace")] = (field[7], int(field[8]))
    return dict(sorted(found.items(), key=lambda item: item[0].lower()))


def speech(words, settings):
    """The words as 16-bit little-endian mono PCM."""
    if not settings.get("tts_url"):
        fail(f"Speech needs tts_url in {SETTINGS}.")
    body = {"input": words, "response_format": "wav"}
    body.update({key: settings["tts_" + key] for key in ("voice", "model") if settings.get("tts_" + key)})
    request = urllib.request.Request(settings["tts_url"], json.dumps(body).encode(), {"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            audio = response.read()
    except OSError as error:
        fail(f"The speech service did not answer: {error}")
    try:
        pcm = subprocess.run(
            ["ffmpeg", "-v", "error", "-i", "pipe:0", "-f", "s16le", "-ar", str(RATE), "-ac", "1", "pipe:1"],
            input=audio, capture_output=True, check=True).stdout
    except (FileNotFoundError, subprocess.CalledProcessError) as error:
        fail(f"ffmpeg could not convert the speech: {error}")
    seconds = len(pcm) / 2 / RATE
    if not pcm or seconds > MAX_SECONDS:
        fail(f"The speech is {seconds:.0f} seconds long. The limit is {MAX_SECONDS}." if pcm else "The speech was empty.")
    return pcm


def send(address, channel, sender, text, pcm):
    sender, text = quote_plus(sender), quote_plus(text)
    key = hashlib.sha256(b"techo5-announce hmac:" + channel.encode()).digest()
    now = int(time.time())
    for attempt in range(2):
        nonce = secrets.token_hex(12)
        signed = ["v1", str(now), nonce, "POST", "/announce", sender, text, "", "", hashlib.sha256(pcm).hexdigest()]
        mac = hmac.new(key, ("\n".join(signed) + "\n").encode(), hashlib.sha256).hexdigest()
        connection = http.client.HTTPConnection(*address, timeout=10)
        try:
            connection.connect()
        except OSError as error:
            return f"FAILED (not reachable: {error})"
        try:
            connection.request("POST", "/announce", pcm, {
                "Content-Type": f"audio/L16; rate={RATE}; channels=1",
                "X-Techo5-From": sender, "X-Techo5-Text": text, "X-Techo5-Auth": f"v1 {now} {nonce} {mac}"})
            response = connection.getresponse()
            response.read()
        except (OSError, http.client.HTTPException) as error:
            return f"UNKNOWN (no answer, it may have played: {error or type(error).__name__})"
        finally:
            connection.close()
        theirs = response.getheader("X-Techo5-Time", "")
        if response.status == 409 and attempt == 0 and theirs.isdigit():
            now = int(theirs)  # sign again by the device's clock
            continue
        if 200 <= response.status < 300:
            return "delivered"
        return "FAILED (" + {403: "different channel, or refused", 503: "not available"}.get(response.status, f"HTTP {response.status}") + ")"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    target = parser.add_mutually_exclusive_group(required=True)
    target.add_argument("--list", action="store_true", help="show the devices online now")
    target.add_argument("--to", metavar="DEVICE", action="append", help="one device; repeat for several")
    target.add_argument("--all", action="store_true", help="every device")
    parser.add_argument("--as", dest="form", choices=["both", "voice", "text"], default="both")
    parser.add_argument("--from", dest="sender", default="Assistant", help="sender to show")
    parser.add_argument("--dry-run", action="store_true", help="do everything except send")
    parser.add_argument("message", nargs="?", default="")
    options = parser.parse_args()

    if options.list:
        print("\n".join(devices()) or "No devices found.")
        return
    message = " ".join(options.message.split())
    if not message:
        fail("Give a message.")
    if options.form != "voice" and len(message) > MAX_TEXT:
        fail(f"The text is {len(message)} characters long. The limit is {MAX_TEXT}.")
    if not 0 < len(options.sender) <= 40:
        fail("The sender's name can have up to 40 characters.")
    settings = load_settings()

    online = devices()
    chosen = online
    if options.to:
        names = {name.lower(): name for name in online}
        missing = [name for name in options.to if name.lower() not in names]
        if missing:
            fail(f"Not online: {', '.join(missing)}. Online now: {', '.join(online) or 'none'}.")
        chosen = {names[name.lower()]: online[names[name.lower()]] for name in options.to}
    if not chosen:
        fail("No devices found.")
    pcm = b"" if options.form == "text" else speech(message, settings)
    text = "" if options.form == "voice" else message
    if options.dry_run:
        print(f"Dry run, nothing was sent. Would send {len(pcm) / 2 / RATE:.1f} s of speech and "
              f"{len(text)} characters of text to: {', '.join(chosen)}")
        return
    with ThreadPoolExecutor(len(chosen)) as pool:
        results = list(pool.map(lambda address: send(address, settings["channel"], options.sender, text, pcm), chosen.values()))
    for name, result in zip(chosen, results):
        print(f"{name}: {result}")
    sys.exit(any(result != "delivered" for result in results))


if __name__ == "__main__":
    main()
