from fieldmedic import __version__
from fieldmedic.__main__ import main


def test_version():
    assert __version__


def test_once_exits_cleanly():
    assert main(["--once"]) == 0
