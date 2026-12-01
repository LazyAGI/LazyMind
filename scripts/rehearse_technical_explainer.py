"""Measure the speaker notes of an exported HTML talk with macOS system speech."""

import argparse
from html.parser import HTMLParser
import json
from pathlib import Path
import re
import subprocess
import tempfile
import wave


class SpeakerNotes(HTMLParser):
    """Extract only marked notes, omitting controls and non-spoken markup."""

    def __init__(self):
        super().__init__()
        self.sections = []
        self.tag = None
        self.hidden = None
        self.parts = []

    def handle_starttag(self, tag, attrs):
        if self.tag is None:
            if tag in ("aside", "details") and "data-speaker-notes" in dict(attrs):
                self.tag = tag
                self.parts = []
        elif tag in ("summary", "script", "style", "button") and self.hidden is None:
            self.hidden = tag
        elif tag in ("p", "li", "br", "div"):
            self.parts.append(" ")

    def handle_endtag(self, tag):
        if self.hidden:
            if self.hidden == tag:
                self.hidden = None
        elif self.tag and self.tag == tag:
            section = " ".join("".join(self.parts).split())
            if not section:
                raise ValueError("A speaker-notes section is empty")
            self.sections.append(section)
            self.tag = None

    def handle_data(self, data):
        if self.tag and not self.hidden:
            self.parts.append(data)


def rehearse(html, output, minutes, voice, rate):
    parser = SpeakerNotes()
    parser.feed(html.read_text(encoding="utf-8"))
    parser.close()
    if parser.tag or not parser.sections:
        raise ValueError("Missing or incomplete data-speaker-notes sections")
    if output.exists():
        raise FileExistsError(output)
    output.parent.mkdir(parents=True, exist_ok=True)
    elapsed = 0
    timeline = []
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        source = Path(tmp) / "notes.txt"
        staged = Path(tmp) / "audio"
        staged.mkdir()
        for i, section in enumerate(parser.sections, 1):
            # Strip system-speech directives embedded in generated prose.
            spoken = re.sub(r"^<spoken_notes>\s*|\s*</spoken_notes>$", "", section)
            source.write_text(re.sub(r"\[\[.*?\]\]", " ", spoken), encoding="utf-8")
            target = staged / f"section-{i:02d}.wav"
            for _ in range(2):
                subprocess.run(["say", "-v", voice, "-r", str(rate), "-f", str(source),
                                "-o", str(target), "--file-format=WAVE",
                                "--data-format=LEI16@22050"], check=True)
                with wave.open(str(target), "rb") as audio:
                    duration = audio.getnframes() / audio.getframerate()
                if duration > 0:
                    break
                target.unlink()
            else:
                raise ValueError(f"Empty audio in section {i}")
            timeline.append({"section": i, "file": target.name, "start_seconds": round(elapsed, 2),
                             "speech_seconds": round(duration, 2)})
            elapsed += duration
        report = {"voice": voice, "rate": rate, "target_minutes": minutes,
                  "speech_seconds": round(elapsed, 2),
                  "within_ten_percent": abs(elapsed - minutes * 60) <= minutes * 6,
                  "sections": timeline}
        (staged / "timeline.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
        staged.rename(output)
    return report


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("html", type=Path)
    cli.add_argument("output", type=Path, help="New directory for playable WAVs and timeline.json")
    cli.add_argument("--minutes", required=True, type=float)
    cli.add_argument("--voice", default="Tingting")
    cli.add_argument("--rate", type=int, default=180)
    args = cli.parse_args()
    if args.minutes <= 0 or args.rate <= 0:
        cli.error("duration and rate must be positive")
    measured = rehearse(args.html, args.output, args.minutes, args.voice, args.rate)
    print(json.dumps(measured, ensure_ascii=False))
    raise SystemExit(0 if measured["within_ten_percent"] else 1)
