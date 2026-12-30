"""Run selected ONVIF client scenarios. Missing or skipped tests fail the check."""

import json
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
# Profile letters, module, test. The scope of each check is in docs/coverage.md.
CHECKS = [
    ("TGMSACD", "internal/auth", "TestHTTP401AdvancesAndDigestOmitsUsernameToken"),
    ("TGMSACD", ".", "TestProfilesHTTP401UsesStoredCredentials"),
    ("TGMSACD", ".", "TestProbeDirectedUnicastReturnsHeardDevices"),
    ("TGMSACD", ".", "TestCreatePullRenewUnsubscribe"),
    ("TGS", ".", "TestCameraActions"),
    ("TMS", ".", "TestProfileTransportAndPTZ"),
    ("TMS", "tools/ui", "TestMetadataTransports"),
    ("T", "tools/ui", "TestMediaEncoderUpdate"),
    ("G", ".", "TestProfileGEvents"),
    ("G", "tools/ui", "TestLoopbackTracks"),
    ("GS", "tools/ui", "TestLegacyVideo"),
    ("M", ".", "TestProfileMAnalytics"),
    ("M", "tools/mqtt", "TestMQTTExchange"),
    ("ACD", ".", "TestProfilesACD"),
    ("cloud", "cloud", "TestCloudExchange"),
    ("cloud", "cloud", "TestCloudRejections"),
]


def main():
    selected = sys.argv[1:] or list("TGMSACD") + ["cloud"]
    for profile in selected:
        if profile not in [*list("TGMSACD"), "cloud"]:
            sys.exit(f"Unknown or unavailable profile {profile}")
    groups = {}
    for profiles, directory, test in CHECKS:
        if any(p in profiles for p in selected):
            groups.setdefault(directory, []).append(test)
    for directory, tests in groups.items():
        pattern = "^(" + "|".join(tests) + ")$"
        run = subprocess.run(
            ["go", "test", "-count=1", "-json", "-run", pattern, "."],
            cwd=ROOT / directory, capture_output=True, text=True,
        )
        passed = set()
        for line in run.stdout.splitlines():
            event = json.loads(line)
            if event["Action"] == "pass":
                passed.add(event.get("Test"))
            if event["Action"] == "skip":
                sys.exit(f"Skipped requirement check in {directory}: {event.get('Test')}")
        missing = set(tests) - passed
        if run.returncode or missing:
            sys.exit(f"{directory} missing or failed {missing}\n{run.stdout}{run.stderr}")
        print(directory, *tests)


if __name__ == "__main__":
    main()
