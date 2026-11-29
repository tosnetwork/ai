#!/usr/bin/env python3
"""Local V2 evidence preparation; live execution is deliberately gated."""

import sys

from prepare import main

if __name__ == "__main__":
    sys.argv[1:1] = ["--scenario", "first-contact"]
    main()
