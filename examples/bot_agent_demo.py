#!/usr/bin/env python3
"""
VRMLanServer Desktop Bot / AI Agent Demo (Zero external dependencies — Python 3 stdlib only).

Usage:
  1. Launch standalone Bot client: bin/client/vrm-bot.exe (optionally pass `-server 127.0.0.1:25545`).
  2. Connect to a room in the UI or pass `--server 127.0.0.1:25545` to this script.
  3. Run:
       python examples/bot_agent_demo.py
       python examples/bot_agent_demo.py --once   # inspect state + save first_person vision JPEG once
"""

from __future__ import annotations

import argparse
import base64
import json
import math
import pathlib
import struct
import time
import urllib.error
import urllib.parse
import urllib.request


def make_chime_wav_bytes(freq_hz: float = 523.25, duration_sec: float = 0.45, sample_rate: int = 16000) -> bytes:
    """Synthesizes a soft sine-wave chime in-memory as a 16kHz mono PCM16 WAV."""
    n = int(sample_rate * duration_sec)
    pcm = bytearray(n * 2)
    for i in range(n):
        t = i / sample_rate
        env = min(1.0, i / 400.0) * math.exp(-3.5 * t)
        val = int(max(-1.0, min(1.0, math.sin(2.0 * math.pi * freq_hz * t) * 0.4 * env)) * 32767)
        struct.pack_into("<h", pcm, i * 2, val)

    header = struct.pack(
        "<4sI4s4sIHHIIHH4sI",
        b"RIFF",
        36 + len(pcm),
        b"WAVE",
        b"fmt ",
        16,
        1,
        1,
        sample_rate,
        sample_rate * 2,
        2,
        16,
        b"data",
        len(pcm),
    )
    return header + bytes(pcm)


class BotClient:
    def __init__(self, base_url: str, token: str) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token

    def _request(self, method: str, path: str, body: dict | None = None, timeout: float = 6.0) -> dict:
        data = None if body is None else json.dumps(body).encode("utf-8")
        req = urllib.request.Request(self.base_url + path, data=data, method=method)
        req.add_header("Authorization", f"Bearer {self.token}")
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:
                return json.loads(resp.read().decode("utf-8"))
        except urllib.error.HTTPError as exc:
            err_body = exc.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"HTTP {exc.code} on {method} {path}: {err_body}") from exc

    def get_state(self, include_assets: bool = False) -> dict:
        qs = "?includeAssets=true" if include_assets else ""
        return self._request("GET", f"/api/v1/bot/state{qs}")

    def poll_events(self, since_seq: int = 0, limit: int = 50) -> dict:
        return self._request("GET", f"/api/v1/bot/events?sinceSeq={since_seq}&limit={limit}")

    def connect(self, server_addr: str, password: str = "", room_id: int | None = None) -> dict:
        payload: dict = {"action": "connect", "serverAddr": server_addr, "password": password}
        if room_id is not None:
            payload["roomId"] = room_id
        return self._request("POST", "/api/v1/bot/session", payload, timeout=12.0)

    def move(self, **kwargs) -> dict:
        return self._request("POST", "/api/v1/bot/motion/move", kwargs)

    def action(self, **kwargs) -> dict:
        return self._request("POST", "/api/v1/bot/motion/action", kwargs)

    def expression(self, blends: dict[str, float], duration_ms: int = 2500) -> dict:
        return self._request("POST", "/api/v1/bot/expression", {"blends": blends, "durationMs": duration_ms})

    def send_chat(self, text: str) -> dict:
        return self._request("POST", "/api/v1/bot/chat", {"text": text})

    def speak_wav(self, wav_bytes: bytes, interrupt: bool = True) -> dict:
        return self._request(
            "POST",
            "/api/v1/bot/voice/speak",
            {"wavBase64": base64.b64encode(wav_bytes).decode("ascii"), "interrupt": interrupt},
        )

    def get_vision_json(self, mode: str = "first_person", player_id: int | None = None) -> dict:
        params = {"mode": mode, "format": "json"}
        if player_id is not None:
            params["playerId"] = str(player_id)
        qs = urllib.parse.urlencode(params)
        return self._request("GET", f"/api/v1/bot/vision?{qs}", timeout=5.0)


def load_defaults(config_path: pathlib.Path) -> tuple[str, str]:
    if not config_path.exists():
        return "http://127.0.0.1:25600", ""
    cfg = json.loads(config_path.read_text(encoding="utf-8"))
    addr = cfg.get("listenAddr") or "127.0.0.1:25600"
    if not addr.startswith("http://") and not addr.startswith("https://"):
        addr = f"http://{addr}"
    return addr, cfg.get("authToken", "")


def main() -> None:
    parser = argparse.ArgumentParser(description="VRMLanServer Desktop Bot Python Demo")
    parser.add_argument("--config", default="bot_config.json", help="Path to bot_config.json")
    parser.add_argument("--url", default="", help="Override Bot API base URL (e.g. http://127.0.0.1:25600)")
    parser.add_argument("--token", default="", help="Override Bearer token")
    parser.add_argument("--server", default="", help="Auto-connect target server (e.g. 127.0.0.1:25545)")
    parser.add_argument("--password", default="", help="Optional server room password")
    parser.add_argument("--vision-out", default="bot_vision_latest.jpg", help="JPEG output path")
    parser.add_argument("--once", action="store_true", help="Inspect state + capture vision once and exit")
    args = parser.parse_args()

    default_url, default_token = load_defaults(pathlib.Path(args.config))
    base_url = args.url or default_url
    token = args.token or default_token
    if not token:
        raise SystemExit("Auth token not found; pass --token or run client once to generate bot_config.json")

    bot = BotClient(base_url, token)
    state = bot.get_state(include_assets=True)
    if args.server and not state.get("connected"):
        print(f"Connecting Bot to {args.server} ...")
        print(bot.connect(args.server, args.password))
        time.sleep(0.5)
        state = bot.get_state(include_assets=True)

    print("Connected:", state.get("connected"), "| Self:", state.get("self"))
    print("Online remote players:", len(state.get("players", [])))

    if state.get("connected"):
        vis = bot.get_vision_json(mode="first_person")
        img_bytes = base64.b64decode(vis["imageBase64"])
        pathlib.Path(args.vision_out).write_bytes(img_bytes)
        print(
            f"Saved vision JPEG ({vis['width']}x{vis['height']}, {len(img_bytes)} bytes) -> {args.vision_out}"
        )
        print("Visible players:", vis.get("visiblePlayers", []))

    if args.once:
        return

    last_seq = int(state.get("lastSeq", 0))
    self_id = int(state.get("self", {}).get("playerId", 0))
    print("Listening for chat & VAD utterances (commands: '过来', '看我', '笑', '跳', '说话', '停')...")

    while True:
        try:
            polled = bot.poll_events(since_seq=last_seq, limit=50)
            last_seq = int(polled.get("lastSeq", last_seq))
            for ev in polled.get("events", []):
                ev_type = ev.get("type")
                data = ev.get("data") or {}
                if ev_type == "voice_utterance":
                    print(
                        f"[Voice] Player #{data.get('playerId')} ({data.get('name')}): "
                        f"{data.get('durationMs')}ms ({data.get('reason')}) -> {data.get('downloadUrl')}"
                    )
                    continue
                if ev_type != "chat":
                    continue
                sender_id = int(data.get("playerId", 0))
                if sender_id == self_id:
                    continue
                text = str(data.get("text", "")).strip()
                lower = text.lower()
                print(f"[Chat] {data.get('name')} (#{sender_id}): {text}")

                if "过来" in text or "come" in lower:
                    bot.move(mode="follow", playerId=sender_id, distance=1.6)
                    bot.send_chat(f"收到 {data.get('name')}，正在走过去！")
                elif "看我" in text or "look" in lower:
                    bot.move(mode="look_at", playerId=sender_id)
                    vis = bot.get_vision_json(mode="look_at", player_id=sender_id)
                    pathlib.Path(args.vision_out).write_bytes(base64.b64decode(vis["imageBase64"]))
                    bot.send_chat(f"我看见 {data.get('name')} 了，视野内共 {len(vis.get('visiblePlayers', []))} 人！")
                elif "笑" in text or "happy" in lower:
                    bot.expression({"happy": 0.9}, duration_ms=3000)
                elif "跳" in text or "jump" in lower:
                    bot.action(jump=True)
                elif "说话" in text or "speak" in lower:
                    bot.speak_wav(make_chime_wav_bytes(), interrupt=True)
                elif "停" in text or "stop" in lower:
                    bot.move(mode="stop")
        except KeyboardInterrupt:
            print("\nExiting demo.")
            break
        except Exception as exc:  # noqa: BLE001
            print("Demo loop warning:", exc)
        time.sleep(0.4)


if __name__ == "__main__":
    main()
