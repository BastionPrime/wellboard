"""Offline lifecycle tests for the disposable ARM guest bridge."""
import contextlib
import importlib.util
import io
import json
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location('arm_swap', Path(__file__).with_name('manual-arm-swap.py'))
swap = importlib.util.module_from_spec(spec)
spec.loader.exec_module(swap)


class TestGuestBridge(unittest.TestCase):
    def test_subnet_excludes_docker_and_host_routes(self):
        configs = json.dumps([{'Subnet': '172.31.0.0/29'}, {'Subnet': 'fd00::/64'}])
        routes = json.dumps([{'dst': 'default'}, {'dst': '172.31.0.9'}, {'dst': '172.31.0.16/28'}])
        with patch.object(swap.sp, 'check_output', side_effect=['a'*64, configs, routes]):
            self.assertEqual(swap.guest_subnet(), '172.31.0.32/29')
        with patch.object(swap.sp, 'check_output', side_effect=['a'*64, 'null', '[{"dst":"172.31.0.0/16"}]']):
            with self.assertRaisesRegex(ValueError, 'no free'):
                swap.guest_subnet()
        with patch.object(swap.sp, 'check_output', side_effect=['a'*64, '']):
            with self.assertRaisesRegex(ValueError, 'incomplete'):
                swap.guest_subnet()

    @contextlib.contextmanager
    def docker(self, *, timeout=False):
        subnet, ident = '172.31.0.0/29', 'c'*64
        state = {}

        def reply(args, **kwargs):
            self.assertEqual(args[:2], ['docker', 'network'])
            if args[2] == 'ls':
                self.assertIn('--no-trunc', args)
                self.assertIn('--filter', args)
                return ident if state else ''
            if args[2] == 'create':
                name = args[-1]
                self.assertRegex(name, r'^wb-arm-swap-net-[0-9a-f]{12}$')
                self.assertIn('--ipv6=false', args)
                self.assertIn(swap.BRIDGE_LABEL + '=' + name, args)
                self.assertIn(swap.BRIDGE_ICC + '=false', args)
                self.assertEqual(args[args.index('--subnet')+1], subnet)
                state.update(Id=ident, Name=name, Labels={swap.BRIDGE_LABEL: name}, Driver='bridge',
                             Scope='local', Containers={}, Internal=False, EnableIPv6=False,
                             IPAM={'Config': [{'Subnet': subnet}]}, Options={swap.BRIDGE_ICC: 'false'})
                if timeout:
                    raise subprocess.TimeoutExpired('docker', 45)
                return ident
            self.assertEqual(args[2:], ['inspect', ident])
            return json.dumps([state])

        def remove(args, **kwargs):
            self.assertEqual(args, ['docker', 'network', 'rm', ident])
            self.assertTrue(kwargs['check'])
            state.clear()

        with patch.object(swap, 'guest_subnet', return_value=subnet), \
                patch.object(swap.sp, 'check_output', side_effect=reply), \
                patch.object(swap.sp, 'run', side_effect=remove) as rm, \
                patch.object(swap.Path, 'is_dir', return_value=True), \
                patch.object(swap.Path, 'exists', return_value=False), contextlib.redirect_stdout(io.StringIO()):
            yield state, rm

    def test_cleanup_after_guest_exception_and_lost_create_reply(self):
        with self.docker() as (state, rm):
            with self.assertRaisesRegex(RuntimeError, 'guest failed'):
                with swap.isolated_bridge_network() as ident:
                    self.assertEqual(ident, state['Id'])
                    raise RuntimeError('guest failed')
            rm.assert_called_once()
            self.assertEqual(state, {})
        with self.docker(timeout=True) as (state, rm):
            with self.assertRaises(subprocess.TimeoutExpired):
                with swap.isolated_bridge_network():
                    self.fail('guest started after timeout')
            rm.assert_called_once()
            self.assertEqual(state, {})

    def test_never_remove_foreign_or_busy_network(self):
        for field, value in [('Id', 'd'*64), ('Name', 'other'), ('Labels', {}), ('Scope', 'swarm'),
                             ('Driver', 'overlay'), ('Containers', {'other': {}})]:
            with self.subTest(field=field), self.docker() as (state, rm):
                with self.assertRaisesRegex(ValueError, 'identity or membership'):
                    with swap.isolated_bridge_network():
                        state[field] = value
                rm.assert_not_called()


if __name__ == '__main__':
    unittest.main()
