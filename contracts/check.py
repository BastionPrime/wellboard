"""Offline v0 contract checks on the build host (python3-jsonschema)."""
import json
from jsonschema.exceptions import ValidationError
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
def rejects(name, value, schema=None):
    try:
        check(name, value, schema)
    except ValidationError:
        return
    raise AssertionError(value)


for invalid in [{'id':'sites'}, {'revision':1}, {'id':'sites','revision':0}, {'id':'sites','revision':1,'url':'https://example.invalid'}]:
    rejects(api, invalid, doc['methods']['rulesets.refresh']['request'])

close = doc['methods']['connections.close']
check(api, {'data': {'closed': False}}, close['reply'])
for invalid in [{'id': 'conn_1'}, {'id': 'all'}, {}, {'id': 'abcdef01-2345-4678-89ab-cdef01234567', 'all': True}]:
    rejects(api, invalid, close['request'])

status = doc['$defs']['Status']
base = {'revision': 1, 'drift': False}
check(api, base, status)
channel = examples['status']['response']['data']['wan_channels'][0]
for invalid in [dict(channel, tracking='ok'), dict(channel, track_ip=[]),
                {k: v for k, v in channel.items() if k != 'link'}]:
    rejects(api, dict(base, wan_channels=[invalid]), status)
rejects(api, dict(base, wan_channels=[channel] * 3), status)

cases = load('model/profile-cases.json')
for case in cases.values():
    (check if case['valid'] else rejects)('model/profile.schema.json', case['profile'])
route = examples['routes.explain']['response']['data']
for key in doc['$defs']['Route']['required']:
    rejects(api, {k: v for k, v in route.items() if k != key}, doc['$defs']['Route'])
results = dict(Transaction=load('fixtures/apply-states.json')[0], Check={'delay_ms': 1},
               Revision={'revision': 1}, Draft={'revision': 2}, Diagnostics={'healthy': True},
               Profile=load('fixtures/acceptance-profile.json'), EncryptedBackup={'ciphertext': 'opaque'})
diag = doc['$defs']['Diagnostics']
report = dict(healthy=False, revision=3, available_disk_kib=0, available_memory_kib=10,
              checks=[dict(id='wan', state='unknown'), dict(id='disk', state='failed')])
check(api, report, diag)
for invalid in [dict(available_memory_kib=-1), dict(revision=0), dict(checks=[]),
                dict(checks=[dict(id='wan', state='ok', detail='not allowed')]),
                dict(checks=[dict(id='wan', state='pending')])]:
    rejects(api, {**report, **invalid}, diag)
task = doc['$defs']['Task']
methods = [k for k, v in catalog.items() if v['async_task']]
assert len(methods) == 10 and set(methods) == set(task['properties']['method']['enum'])
for method in methods:
    running = dict(id='job', method=method, state='running')
    result = results[catalog[method]['response']]
    error = {'code': 'timeout'}
    done = dict(running, state='done', result=result)
    failed = dict(running, state='failed', error=error)
    for value in (running, done, failed):
        check(api, value, task)
    wrong = results['Check'] if result != results['Check'] else results['Diagnostics']
    for value in (dict(running, result=result), dict(running, error=error),
                  dict(running, state='done'), dict(running, state='failed'),
                  dict(done, result=wrong), dict(done, error=error), dict(failed, result=result)):
        rejects(api, value, task)
print(len(cases), 'profile cases;', len(methods), 'async methods OK')
print('v0 schemas and fixtures OK:', len(catalog), 'methods')
