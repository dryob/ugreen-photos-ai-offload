"""Explicit stock CPU worker basenames for import and launch."""

import argparse

WORKERS = {
    "itm_image": "itm_image_ai_sdk_server",
    "itm_text": "itm_text_ai_sdk_server",
    "ocr": "ocr_ai_sdk_server",
    "mainbody_recognition": "mainbody_recognition_ai_sdk_server",
    "save_head": "save_head_ai_sdk_server",
    "nsfw": "porn_ai_sdk_server",
    "similar_cluster": "similar_cluster_ai_sdk_server",
}
DEFAULT_WORKER = "itm_image"


def add_worker_option(parser: argparse.ArgumentParser) -> None:
    parser.add_argument(
        "--worker", choices=WORKERS, default=DEFAULT_WORKER,
        help="stock CPU worker (default: %(default)s)",
    )