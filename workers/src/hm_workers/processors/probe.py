"""probe@1: metadata, thumbnail and a browser-playable (and masked) proxy when needed."""

from __future__ import annotations

from fractions import Fraction
from pathlib import Path

from .common import BadInput, apply_masks, iter_frames, open_video, parse_masks, save_jpeg


def _metadata(media: Path) -> dict:
    with open_video(media) as c:
        v = c.streams.video[0]
        audio = c.streams.audio[0] if c.streams.audio else None
        duration = c.duration / 1000 if c.duration else None
        meta = {
            "width": v.cctx.width,
            "height": v.cctx.height,
            "video_codec": v.cctx.name,
            "audio_codec": audio.cctx.name if audio else None,
            "fps": round(float(v.average_rate), 3) if v.average_rate else None,
            "has_audio": audio is not None,
            "duration_ms": int(duration) if duration else None,
        }
        audio_ok = audio is None or meta["audio_codec"] in ("aac", "mp3", "mp3float")
        meta["browser_playable"] = bool(
            {"mp4", "mov"} & set(c.format.name.split(","))
            and meta["video_codec"] == "h264"
            and v.cctx.pix_fmt in ("yuv420p", "yuvj420p")
            and audio_ok
        )
        return meta


def _write_proxy(media: Path, target: Path, masks: list, with_audio: bool, fps: float) -> None:
    import av

    with av.open(str(target), "w", options={"movflags": "faststart"}) as out:
        audio_out = resampler = None
        with open_video(media) as source:
            source_video = source.streams.video[0].codec_context
            scale = min(1.0, 1280 / source_video.width)
            size = (int(source_video.width * scale) // 2 * 2,
                    int(source_video.height * scale) // 2 * 2)
            streams = [source.streams.video[0]]
            rate = Fraction(fps).limit_denominator(1000)
            # Every output stream must exist before the first packet is muxed.
            video = out.add_stream("libx264", rate=rate)
            encoder = video.codec_context
            encoder.width, encoder.height, encoder.pix_fmt = *size, "yuv420p"
            encoder.options = {"crf": "26", "preset": "veryfast"}
            encoder.time_base = Fraction(1, 1000)
            if with_audio and source.streams.audio:
                streams.append(source.streams.audio[0])
                audio_out = out.add_stream("aac", rate=48000)
                audio_out.codec_context.layout = "mono"
                resampler = av.AudioResampler(format="fltp", layout="mono", rate=48000)
            first_time, last_pts, frames = None, -1, 0
            for packet in source.demux(streams):
                for frame in packet.decode():
                    if isinstance(frame, av.VideoFrame):
                        image = apply_masks(frame.to_ndarray(format="bgr24"), masks)
                        t = frame.time or 0.0
                        first_time = t if first_time is None else first_time
                        pts = max(int(round((t - first_time) * 1000)), last_pts + 1)
                        last_pts = pts
                        new = av.VideoFrame.from_ndarray(image, format="bgr24").reformat(
                            width=size[0], height=size[1], format="yuv420p")
                        new.pts, new.time_base = pts, Fraction(1, 1000)
                        out.mux(video.encode(new))
                        frames += 1
                    elif audio_out is not None:
                        for chunk in resampler.resample(frame):
                            out.mux(audio_out.encode(chunk))
        if not frames:
            raise BadInput("no decodable frame")
        out.mux(video.encode())
        if audio_out is not None:
            out.mux(audio_out.encode())


def run(media: Path, params: dict, out: Path) -> dict:
    masks = parse_masks(params)
    meta = _metadata(media)
    half = (meta["duration_ms"] or 0) / 2
    chosen = None
    for t_ms, image in iter_frames(media, None, masks):
        chosen = (t_ms, image)
        if t_ms >= half:
            break
    if chosen is None:
        raise BadInput("no decodable frame")
    save_jpeg(out / "thumbnail.jpg", chosen[1], max_width=640)
    artifacts = [{"name": "thumbnail.jpg", "kind": "thumbnail", "t_ms": chosen[0]}]
    # With masks, the unmasked original must not be what a browser is served.
    if masks or not meta["browser_playable"]:
        _write_proxy(media, out / "proxy.mp4", masks, params.get("audio") is True,
                     meta["fps"] or 15)
        artifacts.append({"name": "proxy.mp4", "kind": "proxy", "t_ms": 0})
    return {**meta, "artifacts": artifacts}
