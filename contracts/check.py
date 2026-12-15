"""Offline v0 contract checks on the build host (python3-jsonschema)."""
import json
from pathlib import Path
from jsonschema import Draft202012Validator as Validator, RefResolver

ROOT = Path(__file__).resolve().parent


def load(name):
    return json.loads((ROOT / name).read_text())


def check(name, data, part=None):
    doc = load(name)
    resolver = RefResolver((ROOT / name).as_uri(), doc)
    Validator(part or doc, resolver=resolver).validate(data)


for path in [*ROOT.glob('*/*.schema.json'), ROOT / 'api/errors.json']:
    Validator.check_schema(load(path))
check('model/profile.schema.json', load('fixtures/acceptance-profile.json'))
for tx in load('fixtures/apply-states.json'):
    check('model/transaction.schema.json', tx)
api = 'api/wellboard-api.yaml'
doc = load(api)
check(api, load('fixtures/connections.json'), doc['$defs']['Connections'])
examples = load('v0/fixtures.json')
catalog = load('v0/methods.json')
assert examples.keys() == catalog.keys() == doc['methods'].keys()
for method, spec in doc['methods'].items():
    assert all(spec[k] == v for k, v in catalog[method].items())
    check(api, examples[method]['request'], spec['request'])
    check(api, examples[method]['response'], spec['reply'])
print('v0 schemas and fixtures OK:', len(catalog), 'methods')
