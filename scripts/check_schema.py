"""Check the editor schema and CLI against a shared set of fixtures."""
import json
from pathlib import Path
import subprocess
import tempfile

import yaml
from jsonschema import Draft202012Validator

ROOT = Path(__file__).resolve().parents[1]
schema = json.loads((ROOT / "schemas/minio-manager.schema.json").read_text())
Draft202012Validator.check_schema(schema)
validator = Draft202012Validator(schema)
fixtures = [
    (True, (ROOT / "configs/minimal.yaml").read_text()),
    (True, (ROOT / "configs/example.yaml").read_text()),
    (True, "users: [{name: backend, password: env://SECRET, policies: []}]"),
    (True, "buckets: [{name: app-data, tags: {}, quota_gb: 0}]"),
    (True, "state: {enabled: false}\nmanagement: {existing_resources: create-only}"),
    (False, "state: {enabled: false}\nmanagement: {existing_resources: managed-only}"),
    (False, "state: {name: demo, path: other.json}"),
    (False, "buckets: [{name: data, object_locking: true, versioning: false}]"),
    (False, "users: [{name: backend, password: env://SECRET, enabled: null}]"),
    (False, "users: [{name: backend, password: env://SECRET, policies: null}]"),
    (False, "buckets: [{name: data, quota_gb: null}]"),
    (False, "buckets: [{name: data, quota_gb: -1}]"),
    (False, "buckets: [{name: data, lifecyle_days: 1}]"),
    (False, "users: [{name: backend}]"),
]
with tempfile.TemporaryDirectory() as folder:
    exe = Path(folder) / "minio-manager"
    subprocess.run(["go", "build", "-o", exe, "./cmd/minio-manager"], cwd=ROOT, check=True)
    file = Path(folder) / "fixture.yaml"
    for index, (expected, document) in enumerate(fixtures):
        file.write_text(document)
        errors = list(validator.iter_errors(yaml.safe_load(document)))
        result = subprocess.run([exe, "validate", "--config", file], capture_output=True, text=True)
        if (not errors) != expected or result.returncode != int(not expected):
            raise SystemExit(f"fixture {index}: expected valid={expected}, schema={errors}, CLI={result.stderr}")
print(f"Schema and CLI agree on {len(fixtures)} fixtures")
