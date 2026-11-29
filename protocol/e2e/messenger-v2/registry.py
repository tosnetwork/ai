#!/usr/bin/env python3
"""Local V2 registry-epoch evidence preparation (A17, A19); live execution is gated."""

import sys

from prepare import main

if __name__ == "__main__":
    sys.argv[1:1] = ["--scenario", "registry"]
    main()
