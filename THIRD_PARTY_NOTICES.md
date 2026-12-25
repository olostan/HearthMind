# Third-party model notices

Weights are downloaded at setup from the pinned revisions in
`workers/models.lock.json`; none are redistributed in this repository. Licences
are as the upstream repositories declare them. Training-data terms were not reviewed.

| Model | Source | Licence |
|---|---|---|
| detector-dfine-s | https://huggingface.co/onnx-community/dfine_s_coco-ONNX | Apache-2.0 (upstream ustc-community/dfine-small-coco) |
| detector-rfdetr-nano | https://huggingface.co/onnx-community/rfdetr_nano-ONNX | Apache-2.0 |
| face-yunet | https://huggingface.co/opencv/face_detection_yunet | MIT |
| face-sface | https://huggingface.co/opencv/face_recognition_sface | Apache-2.0 |
| appearance-clip-l | https://huggingface.co/Xenova/clip-vit-large-patch14 | MIT (upstream openai/clip-vit-large-patch14) |
| speech-whisper-small | https://huggingface.co/Systran/faster-whisper-small | MIT |
| speech-whisper-turbo | https://huggingface.co/mobiuslabsgmbh/faster-whisper-large-v3-turbo | MIT |
| embed-bge-m3 | https://huggingface.co/BAAI/bge-m3 | MIT |
| embed-e5-small | https://huggingface.co/intfloat/multilingual-e5-small | MIT |
| audio-ced-tiny | https://huggingface.co/mispeech/ced-tiny | Apache-2.0 |
| diar-segmentation | https://huggingface.co/onnx-community/pyannote-segmentation-3.0 | MIT (upstream pyannote/segmentation-3.0) |
| diar-embedding | https://huggingface.co/onnx-community/wespeaker-voxceleb-resnet34-LM | CC-BY-4.0 (WeSpeaker; attribution required) |
| ocr-det | https://huggingface.co/PaddlePaddle/PP-OCRv5_mobile_det_onnx | Apache-2.0 |
| ocr-rec-eslav | https://huggingface.co/PaddlePaddle/eslav_PP-OCRv5_mobile_rec_onnx | Apache-2.0 |

## Attribution

Speaker embeddings use WeSpeaker `voxceleb-resnet34-LM` (the WeSpeaker authors),
converted to ONNX by onnx-community, licensed CC BY 4.0:
https://creativecommons.org/licenses/by/4.0/
