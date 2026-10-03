"""FieldMedic entrypoint. Placeholder loop until metrics/agent/safety modules land."""

import argparse
import logging
import os
import time

from fieldmedic import __version__

log = logging.getLogger("fieldmedic")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="fieldmedic")
    parser.add_argument("--once", action="store_true", help="run a single tick and exit")
    args = parser.parse_args(argv)

    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    interval = int(os.environ.get("FIELDMEDIC_INTERVAL_SECONDS", "30"))
    log.info("fieldmedic %s starting (interval=%ss)", __version__, interval)

    while True:
        log.info("tick")
        if args.once:
            return 0
        time.sleep(interval)


if __name__ == "__main__":
    raise SystemExit(main())
