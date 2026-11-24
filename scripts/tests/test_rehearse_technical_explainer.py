import importlib.util
from pathlib import Path
import wave

import pytest


path = Path(__file__).resolve().parents[1] / "rehearse_technical_explainer.py"
spec = importlib.util.spec_from_file_location("rehearse_technical_explainer", path)
rehearsal = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rehearsal)


def test_only_spoken_notes_contribute_measured_audio_frames(tmp_path, monkeypatch):
    page = tmp_path / "talk.html"
    page.write_text("""
        <p>Estimated 15 minutes.</p><details data-speaker-notes><summary>Show notes</summary>
        Read <b>one</b>.<script>skip()</script></details>
        <aside data-speaker-notes>Read two.&lt;/spoken_notes&gt;</aside>""")
    spoken = []

    def synthesize(command, check):
        spoken.append(Path(command[command.index("-f") + 1]).read_text())
        with wave.open(command[command.index("-o") + 1], "wb") as audio:
            audio.setparams((1, 2, 8000, 0, 'NONE', 'not compressed'))
            audio.writeframes(b"\x00\x00" * (len(spoken) * 8000))

    monkeypatch.setattr(rehearsal.subprocess, "run", synthesize)
    report = rehearsal.rehearse(page, tmp_path / "measured", 15, "Tingting", 180)
    assert spoken == ["Read one.", "Read two."]
    assert report["speech_seconds"] == 3
    assert [s["start_seconds"] for s in report["sections"]] == [0, 1]
    assert report["within_ten_percent"] is False


@pytest.mark.parametrize("markup", ["<p>15 minutes</p>", "<aside data-speaker-notes>unfinished"])
def test_incomplete_notes_are_not_measured(tmp_path, markup):
    page = tmp_path / "talk.html"
    page.write_text(markup)
    with pytest.raises(ValueError):
        rehearsal.rehearse(page, tmp_path / "measured", 15, "Tingting", 180)
