"""An app that has never heard of ozymandias: Flask, requests and stock OpenTelemetry.

``opentelemetry-instrument`` sets up tracing, metrics and logs from the ``OTEL_*``
environment, and instruments Flask and requests. The only telemetry in the code is the one
metric the app itself knows about, through OpenTelemetry's own API.

Run it (the agent listens on OpenTelemetry's default port, so it needs no address)::

    . ./otel.env && uv run opentelemetry-instrument python app.py    # serves on :5070

``GET /orders/<id>`` asks another service, at ``STOCK_URL``, about the item. With
``examples/flask-app`` there, and its ``PRICE_URL`` pointing back here, one trace crosses
from OpenTelemetry to the ozymandias SDK and back.
"""

from __future__ import annotations

import logging
import os

import requests
from flask import Flask
from opentelemetry import metrics

logging.basicConfig(level=logging.INFO)
log = logging.getLogger("otel-example")
app = Flask(__name__)
orders = metrics.get_meter("otel-example").create_counter("orders.placed")


@app.get("/orders/<int:item_id>")
def order(item_id: int) -> dict[str, object]:
    item = {"id": item_id}
    if stock := os.environ.get("STOCK_URL"):
        item = requests.get(f"{stock}/items/{item_id}", timeout=5).json()
    orders.add(1, {"channel": "web"})
    log.info("order placed", extra={"item_id": item_id})
    return {"ordered": item}


@app.get("/price/<int:item_id>")
def price(item_id: int) -> dict[str, int]:
    return {"cents": 100 * item_id + 99}


if __name__ == "__main__":
    app.run(host="127.0.0.1", port=int(os.environ.get("PORT", "5070")))
