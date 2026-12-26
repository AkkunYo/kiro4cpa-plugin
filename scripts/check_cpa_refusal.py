"""Run the plugin's SSE through both CPA translators without adding host dependencies."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile


root = Path(__file__).resolve().parents[1]
package = root / "internal" / "kiro"
sdk = "github.com/router-for-me/CLIProxyAPI/v8"
with tempfile.TemporaryDirectory() as tmp:
    overlay = Path(tmp) / "overlay.json"
    test = package / "cpa_refusal_test.go"
    overlay.write_text(json.dumps({"Replace": {str(test): str(package / "testdata" / test.name)}}))
    for version in ("v8.1.37", "v8.1.38"):
        print(f"Testing CPA {version}", flush=True)
        mod = Path(tmp) / "go.mod"
        for name in ("go.mod", "go.sum"):
            shutil.copyfile(root / name, Path(tmp) / name)
        env = dict(os.environ, GOWORK="off", CPA_COMPAT_VERSION=version, KIRO_PROFILE_TEST_CREDENTIAL="")
        subprocess.run(["go", "mod", "edit", f"-require={sdk}@{version}", str(mod)],
                       cwd=root, env=env, check=True)
        subprocess.run(["go", "test", "-mod=mod", f"-modfile={mod}", f"-overlay={overlay}",
                        "-count=1", "-run", "^TestCPARefusalCompatibility$", "-v", "./internal/kiro"],
                       cwd=root, env=env, check=True)
