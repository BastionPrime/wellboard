"""Exercise the ARM guest runner without starting Docker or using the network."""
import contextlib
import hashlib
import importlib.util
import io
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import call, patch


spec = importlib.util.spec_from_file_location('arm_swap', Path(__file__).with_name('manual-arm-swap.py'))
swap = importlib.util.module_from_spec(spec)
spec.loader.exec_module(swap)


def evidence(phase, role):
    dns = '3' if role == 'ROUTER' else 'true'
    https = 'false' if (phase, role) == ('BLOCKED', 'LAN') else 'true'
    return f'ARM_WAN_{phase}_{role}_OK dns={dns} https={https} syn=3'


def transcript(kill=False, online=True):
    def probes(phase):
        if online:
            return [evidence(phase, 'ROUTER'), evidence(phase, 'LAN')]
        if phase == 'ACTIVE':
            return ['ARM_LAN_TRANSPARENT_OK']
        return ['ARM_RECOVERED_ROUTER_OK', 'ARM_RECOVERED_LAN_OK']

    recovered = []
    for role in ('ROUTER', 'LAN'):
        if online:
            recovered.append(evidence('RECOVERED', role))
        recovered.append(f'    arm_swap_probes_test.go:150: ARM_RECOVERED_{role}_OK')
    return [*probes('LEGACY'), 'ARM_SWAP_LEGACY_READY', 'ARM_SWAP_START', 'ARM_SWAP_CANDIDATE',
            '    arm_swap_guest_test.go:181: ARM_SWAP_ACTIVE 13m28.1s', *probes('ACTIVE'),
            'ARM_SWAP_TRAFFIC', 'ARM_SWAP_KILLED_ACTIVE' if kill else 'ARM_SWAP_RETURN_PENDING',
            'ARM_SWAP_RECOVERED', *recovered, 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']


class TestGuest(unittest.TestCase):
    def exercise(self, lines, *, status='0', online=True, kill=False, preflight=False, installer=False,
                 clean=False, confirm=False, watch_process=False, trial_cli=False, fail_active_lan=False,
                 result_at=None, fail_vpn_exit=False, isolated_bridge=False, delay_return_lan=False):
        with patch.object(swap.pexpect, 'spawn') as spawn, \
                patch.object(swap.sp, 'check_output', return_value=''), \
                patch.object(swap.sp, 'run') as command, contextlib.redirect_stdout(io.StringIO()):
            guest = spawn.return_value
            guest.match.group.return_value = status

            def console(line):
                if 'setup.sh' in line:
                    output = list(lines)
                    output.insert(len(output) if result_at is None else result_at, 'ARM_SWAP_RESULT:' + status)
                    raw = '\r\n'.join([*output, ''])
                    for pos in range(0, len(raw), 17):
                        guest.logfile_read.write(raw[pos:pos+17])

            guest.sendline.side_effect = console
            swap.run_guest('/runtime', '/os', '/kit', kill, preflight, online, installer, clean, confirm,
                           watch_process, trial_cli, fail_active_lan=fail_active_lan, fail_vpn_exit=fail_vpn_exit,
                           isolated_bridge=isolated_bridge, delay_return_lan=delay_return_lan)
            command.assert_not_called()
            guest.close.assert_called_once_with(force=True)
            executable, args = spawn.call_args.args
            self.assertEqual((executable, args[0]), ('docker', 'run'))
            self.assertIn('--read-only', args)
            self.assertIn('-no-reboot', args)
            self.assertIn('--cap-drop=ALL', args)
            self.assertEqual(args[args.index('--user')+1], '65534:65534')
            self.assertFalse(any('hostfwd' in arg or '--privileged' in arg for arg in args))
            return args

    def test_vpn_exit_failure_requires_offline_combined(self):
        with patch.object(swap.pexpect, 'spawn') as spawn:
            base = {'kill_active': False, 'watch_process': True, 'confirm': True}
            for opts in ({'internet': True}, {'internet_preflight': True}, {'installer_preflight': True},
                         {'clean': True}, {'trial_cli': True}, {'kill_active': True}, {'watch_process': False},
                         {'confirm': False}, {'keep_cli': True}, {'return_installed': True}, {'fail_active_lan': True}):
                with self.subTest(opts=opts), self.assertRaisesRegex(ValueError, 'isolated offline combined'):
                    swap.run_guest('/runtime', '/os', '/kit', fail_vpn_exit=True, **(base | opts))
            spawn.assert_not_called()

    def test_fail_vpn_exit_cli_conflicts_before_io(self):
        base = ['manual-arm-swap.py', '/work', '--fail-vpn-exit']
        watch = ['--watch-process-sha', 'b'*64]
        helper = ['--confirm-helper', '/tmp/profile', '--confirm-sha', 'a'*64]
        valid = watch + helper
        conflicts = [['--internet'], ['--internet-preflight-only'], ['--installer-preflight-only'],
                     ['--clean-install'], ['--trial-cli'], ['--keep-cli'], ['--return-installed'],
                     ['--kill-active'], ['--fail-active-lan'], ['--watch-source-sha', '0'*64]]
        for opts in [[], watch, helper, watch + helper[:2], watch + helper[2:],
                     ['--watch-process-sha', '0'*63] + helper, *[valid + flags for flags in conflicts]]:
            with self.subTest(opts=opts), patch.object(sys, 'argv', base + opts), patch.object(swap, 'verify') as verify, \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as result:
                swap.main()
            self.assertEqual(result.exception.code, 2)
            verify.assert_not_called()
        with patch.object(sys, 'argv', base + valid), patch.object(swap.Path, 'cwd', return_value=Path(swap.__file__).resolve().parents[2]), \
                patch.object(swap.Path, 'is_dir', return_value=True), patch.object(swap, 'verify', side_effect=ValueError('accepted')), \
                self.assertRaisesRegex(ValueError, 'accepted'):
            swap.main()

    def test_vpn_exit_evidence(self):
        lines = transcript(online=False)
        lines.insert(lines.index('ARM_SWAP_START'), 'ARM_WATCH_INVALID_PEER_REFUSED')
        lines.insert(lines.index('ARM_SWAP_RECOVERED'), 'ARM_WATCH_AWAITING_PROBES')
        idle = 'ARM_TRIAL_RUNTIME_IDLE core=1 ready=1'
        lines.insert(lines.index('ARM_SWAP_RECOVERED')+1, idle)
        idx = lines.index('ARM_LAN_TRANSPARENT_OK')
        opts = dict(online=False, fail_vpn_exit=True, watch_process=True, confirm=True)
        ready = 'ARM_VPN_EXIT_READY ingress=1 intercepted=1 exit=1 origin=1 wan=1 managed=0 forwarded=0'
        denied = 'ARM_VPN_EXIT_DENIED ingress=2 intercepted=2 exit=2 origin=0 wan=0 managed=0 forwarded=0'
        restored = ready.replace('_READY ', '_RESTORED ')
        lines[idx:idx] = [ready, denied, restored]
        args = self.exercise(lines, **opts)
        self.assertEqual(args[args.index('--network')+1], 'none')
        self.assertEqual(args[args.index('-nic')+1], 'none')
        with self.assertRaises(ValueError):
            self.exercise(lines, online=False)
        for bad in (denied.replace('origin=0', 'origin=1'), denied.replace('wan=0', 'wan=1'),
                    denied.replace('forwarded=0', 'forwarded=1'), denied.replace('managed=0', 'managed=1'),
                    denied.replace('exit=2', 'exit=0'), denied.replace('intercepted=2', 'intercepted=0'),
                    denied.replace('exit=2', 'ex\rit=2'), denied + ' ', denied.replace('DENIED', 'UNKNOWN')):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                self.exercise(lines[:idx+1] + [bad] + lines[idx+2:], **opts)
        for i in range(idx, idx+3):
            for variant in (lines[:i] + lines[i+1:], lines[:i] + [lines[i]] + lines[i:]):
                with self.assertRaises(ValueError):
                    self.exercise(variant, **opts)
        with self.assertRaises(ValueError):
            self.exercise(lines[:idx] + [denied, ready, restored] + lines[idx+3:], **opts)
        with self.assertRaises(ValueError):
            self.exercise(lines, result_at=idx+2, **opts)
        for state in ('core=0 ready=0', 'core=1 ready=0'):
            self.exercise([f'ARM_TRIAL_RUNTIME_IDLE {state}' if x == idle else x for x in lines], **opts)
        for bad in (idle.replace('core=1', 'core=0'), idle.replace('ready=1', 'ready=2'), idle + ' ',
                    'ARM_TRIAL_RUNTIME_IDLE', idle.replace('ready', 're\rady')):
            with self.subTest(bad=bad), self.assertRaisesRegex(ValueError, 'invalid stopped trial runtime evidence'):
                self.exercise([bad if x == idle else x for x in lines], **opts)
        for marker in ('ARM_WATCH_INVALID_PEER_REFUSED', 'ARM_WATCH_AWAITING_PROBES', idle,
                       'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS'):
            with self.subTest(missing=marker), self.assertRaises(ValueError):
                self.exercise([x for x in lines if x != marker], **opts)

    def test_isolation_and_modes(self):
        for kill in (False, True):
            offline = self.exercise(transcript(kill, False), online=False, kill=kill)
            self.assertEqual(offline[offline.index('--network')+1], 'none')
            self.assertEqual(offline[offline.index('-nic')+1], 'none')
            self.assertNotIn('-netdev', offline)
            wan = self.exercise(transcript(kill), kill=kill)
            self.assertEqual(wan[wan.index('--network')+1], 'bridge')
            self.assertEqual(wan.count('-netdev'), 1)
            self.assertIn('ipv6=off', wan[wan.index('-netdev')+1])
            with self.assertRaises(ValueError):
                self.exercise(transcript(kill, False), kill=kill)
            with self.assertRaises(ValueError):
                self.exercise(transcript(kill), kill=not kill)

    def test_isolated_bridge_cli_requires_wan_before_io(self):
        base = ['swap', '/work', '--isolated-bridge']
        for extra in ([], ['--installer-preflight-only'], ['--clean-install']):
            with self.subTest(extra=extra), patch.object(sys, 'argv', base + extra), \
                    patch.object(swap.Path, 'cwd') as cwd, patch.object(swap, 'verify') as verify, \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)
            cwd.assert_not_called()
            verify.assert_not_called()

    def test_isolated_bridge_cli_accepts_both_wan_modes(self):
        root = Path(swap.__file__).parents[2]
        for mode in ('--internet', '--internet-preflight-only'):
            with self.subTest(mode=mode), patch.object(sys, 'argv', ['swap', '/work', '--isolated-bridge', mode]), \
                    patch.object(swap.Path, 'cwd', return_value=root), patch.object(swap.Path, 'is_dir', return_value=True), \
                    patch.object(swap.Path, 'resolve', autospec=True, side_effect=lambda path: path), \
                    patch.object(swap, 'verify', side_effect=ValueError('accepted')) as verify, \
                    self.assertRaisesRegex(ValueError, 'accepted'):
                swap.main()
            verify.assert_called_once_with(Path('/work/arm188/runtime/qemu'), swap.QEMU_SHA)

    def test_isolated_bridge_uses_full_network_id(self):
        network_id = 'b'*64
        with patch.object(swap, 'isolated_bridge_network') as network:
            network.return_value.__enter__.return_value = network_id
            args = self.exercise(transcript(), online=True, isolated_bridge=True)
        network.assert_called_once_with()
        self.assertEqual(args.count('--network'), 1)
        self.assertEqual(args[args.index('--network')+1], network_id)

    def test_isolated_bridge_exits_on_spawn_failure(self):
        error = RuntimeError('spawn failed')
        with patch.object(swap, 'isolated_bridge_network') as network, \
                patch.object(swap.sp, 'check_output', return_value=''), patch.object(swap.sp, 'run'), \
                patch.object(swap.pexpect, 'spawn', side_effect=error) as spawn, \
                self.assertRaisesRegex(RuntimeError, 'spawn failed'):
            network.return_value.__enter__.return_value = 'b'*64
            swap.run_guest('/runtime', '/os', '/kit', False, internet=True, isolated_bridge=True)
        spawn.assert_called_once()
        exit_context = network.return_value.__exit__
        exit_context.assert_called_once()
        self.assertEqual(exit_context.call_args.args[:2], (RuntimeError, error))

    def test_installer_preflight_is_offline_and_cannot_start_a_swap(self):
        paths = ['ARM_RECOVERED_ROUTER_OK', 'ARM_RECOVERED_LAN_OK']
        lines = [*paths, 'ARM_SWAP_LEGACY_READY', 'ARM_INSTALLER_LIVE_REFUSED',
                 'ARM_INSTALLER_INVENTORY_OK', 'ARM_INSTALLER_BAD_KIT_REFUSED',
                 'ARM_INSTALLER_LOCK_REFUSED', 'ARM_INSTALLER_PREFLIGHT_OK',
                 *paths, 'ARM_INSTALLER_STATE_OK']
        args = self.exercise(lines, online=False, installer=True)
        self.assertEqual(args[args.index('--network')+1], 'none')
        self.assertEqual(args[args.index('-nic')+1], 'none')
        for i in range(len(lines)):
            with self.subTest(missing=lines[i]), self.assertRaises(ValueError):
                self.exercise(lines[:i] + lines[i+1:], online=False, installer=True)
        for options in ({'online': True}, {'online': False, 'kill': True}, {'online': False, 'preflight': True}):
            with self.subTest(options=options), self.assertRaises(ValueError):
                self.exercise(lines, installer=True, **options)
        with self.assertRaises(ValueError):
            self.exercise(lines + ['ARM_SWAP_START'], online=False, installer=True)
        with self.assertRaises(ValueError):
            self.exercise(lines, online=False)

    def test_clean_install_is_offline_and_requires_removal(self):
        events = ['ARM_CLEAN_KERNEL_OK', 'ARM_CLEAN_ROOT_OK', 'ARM_CLEAN_DEPS_OK',
                  'ARM_CLEAN_CHECK_OK', 'ARM_CLEAN_INSTALL_OK', 'ARM_CLEAN_OFF_OK',
                  'ARM_CLEAN_LUCI_OK', 'ARM_CLEAN_REMOVE_OK', 'ARM_CLEAN_PASS']
        args = self.exercise(events, online=False, clean=True)
        self.assertEqual(args[args.index('--network')+1], 'none')
        self.assertEqual(args[args.index('-nic')+1], 'none')
        bpi = args.index('file=/vm/rootfs,format=raw,if=none,id=bpi,readonly=on')
        os_disk = args.index('file=/root.img,format=raw,if=none,id=os,snapshot=on')
        self.assertLess(bpi, os_disk)
        self.assertLess(os_disk, args.index('file=/data.img,format=raw,if=none,id=kit,readonly=on'))
        for i in range(len(events)):
            with self.subTest(missing=events[i]), self.assertRaises(ValueError):
                self.exercise(events[:i] + events[i+1:], online=False, clean=True)
        with self.assertRaises(ValueError):
            self.exercise(events, clean=True)
        with self.assertRaises(ValueError):
            self.exercise(events, clean=True, online=False, kill=True)
        for extra in (['--kill-active'], ['--installer-preflight-only'], ['--internet'],
                      ['--internet-preflight-only'], ['--watch-source-sha', '0'*64]):
            args = ['swap', '/tmp', '--clean-install', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)

    def test_installer_rejects_mixed_modes_before_reading_input(self):
        for extra in (['--kill-active'], ['--internet'], ['--internet-preflight-only'], ['--watch-source-sha', '0'*64]):
            args = ['swap', '/tmp', '--installer-preflight-only', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)

    def test_confirmation_requires_both_paths_and_refusals(self):
        blocked = 'ARM_CONFIRM_BLOCKED router=3 lan=0 rejected=7'
        verified = 'ARM_CONFIRM_VERIFIED router=3 lan=3 rejected=0'
        for kill in (False, True):
            lines = transcript(kill)
            start = lines.index('ARM_SWAP_RECOVERED') + 1
            lines[start:-2] = ['ARM_CONFIRM_ID_REFUSED', blocked, verified, 'ARM_CONFIRM_REPEAT_REFUSED']
            self.exercise(lines, kill=kill, confirm=True)
            for i in range(start, len(lines)):
                with self.subTest(missing=lines[i]), self.assertRaises(ValueError):
                    self.exercise(lines[:i] + lines[i+1:], kill=kill, confirm=True)
            for wrong in (blocked.replace('lan=0', 'lan=1'), blocked.replace('router=3', 'router=0'),
                          blocked.replace('rejected=7', 'rejected=2'), 'ARM_CONFIRM_BLOCKED', verified):
                with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                    self.exercise([wrong if x == blocked else x for x in lines], kill=kill, confirm=True)
            for wrong in (verified.replace('lan=3', 'lan=1'), verified.replace('router=3', 'router=0'),
                          verified.replace('rejected=0', 'rejected=1'), 'ARM_CONFIRM_VERIFIED', blocked):
                with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                    self.exercise([wrong if x == verified else x for x in lines], kill=kill, confirm=True)
            with self.assertRaises(ValueError):
                self.exercise(transcript(kill), kill=kill, confirm=True)
            with self.assertRaises(ValueError):
                self.exercise(lines, kill=kill)
            with self.assertRaises(ValueError):
                self.exercise(lines, kill=kill, confirm=True, online=False)

    def test_watch_process_needs_observed_child_exit(self):
        lines = transcript()
        i = lines.index('ARM_SWAP_RECOVERED')
        lines[i+1:-2] = ['ARM_CONFIRM_ID_REFUSED', 'ARM_CONFIRM_BLOCKED router=3 lan=0 rejected=7',
                         'ARM_CONFIRM_VERIFIED router=3 lan=3 rejected=0', 'ARM_CONFIRM_REPEAT_REFUSED']
        marker = '    arm_swap_guest_test.go:218: ARM_WATCH_AWAITING_PROBES'
        valid = lines[:i] + [marker] + lines[i:]
        start = valid.index('ARM_SWAP_START')
        valid.insert(start, 'ARM_WATCH_INVALID_PEER_REFUSED')
        self.exercise(valid, confirm=True, watch_process=True)
        for wrong in (lines, valid + [marker], [x for x in valid if x != marker],
                      [x for x in valid if x != 'ARM_WATCH_INVALID_PEER_REFUSED'],
                      valid[:i+1] + [valid[i+2], marker] + valid[i+3:]):
            with self.assertRaises(ValueError):
                self.exercise(wrong, confirm=True, watch_process=True)
        for options in ({'kill': True, 'confirm': True}, {'confirm': False}, {'online': False, 'confirm': True}):
            with self.assertRaises(ValueError):
                self.exercise(valid, watch_process=True, **options)
        with self.assertRaises(ValueError):
            self.exercise(valid, confirm=True)

    def test_watch_process_bundle_pins_every_source(self):
        with tempfile.TemporaryDirectory() as tmp:
            live = Path(tmp).resolve()/'live'
            staged = live.with_name('staged')
            for name in swap.WATCH_PROCESS_SOURCES:
                for root in (live, staged):
                    (root/name).parent.mkdir(exist_ok=True, parents=True)
                    (root/name).write_text(name if root == live else 'old')
            self.assertEqual(len(set(swap.WATCH_PROCESS_SOURCES)), 37)
            for name in ('preflight', 'return', 'return_data', 'keep_resume', 'trial', 'trial_hwid'):
                self.assertIn(f'internal/migration/manual_{name}.go', swap.WATCH_PROCESS_SOURCES)
            for name in ('trial_stop', 'trial_start', 'trial_probe', 'recovery', 'switch_diagnostic', 'keep_resume'):
                self.assertIn(f'internal/profilecmd/manual_{name}.go', swap.WATCH_PROCESS_SOURCES)
            sha, _ = swap.watch_process_digest(live)
            for name in swap.WATCH_PROCESS_SOURCES:
                (live/name).write_text('changed')
                with self.assertRaises(ValueError):
                    swap.stage_watch_process(live, staged, sha)
                self.assertEqual((staged/name).read_text(), 'old')
                (live/name).write_text(name)
            swap.stage_watch_process(live, staged, sha)
            self.assertEqual(swap.watch_process_digest(staged)[0], sha)
            extra = staged/swap.WATCH_PROCESS_EXTRA[-1]
            extra.unlink()
            swap.stage_watch_process(live, staged, sha)
            self.assertEqual(swap.watch_process_digest(staged)[0], sha)
            extra.unlink()
            for target in (live/swap.WATCH_PROCESS_EXTRA[-1], live/'missing'):
                extra.symlink_to(target)
                with self.assertRaises((ValueError, FileNotFoundError)):
                    swap.stage_watch_process(live, staged, sha)
                self.assertEqual(extra.readlink(), target)
                extra.unlink()
            base = staged/swap.WATCH_PROCESS_BASE[0]
            base.unlink()
            with self.assertRaises(FileNotFoundError):
                swap.stage_watch_process(live, staged, sha)

    def test_confirmation_binary_is_checked_before_guest(self):
        dist = {n: hashlib.sha256(n.encode()).hexdigest() for n in swap.APK_NAMES}
        pins = [*dist.values(), swap.DEPS[swap.FLOCK]]
        header = b'\x7fELF\x02\x01' + bytes(12) + b'\xb7\x00'
        command = b'migrate-manual-confirm-return'
        good = header + command + ''.join(pins).encode()
        with tempfile.TemporaryDirectory() as tmp:
            src = Path(tmp).resolve()/'profile'
            dst = src.with_name('staged')
            src.write_bytes(good)
            digest = swap.digest(src)
            swap.stage_confirmation(src, digest, dst, dist)
            self.assertEqual(dst.read_bytes(), good)
            self.assertEqual(dst.stat().st_mode & 0o777, 0o700)
            preflight = good + b'migrate-manual-install-preflight'
            src.write_bytes(preflight)
            with self.assertRaisesRegex(ValueError, 'permanent install CLI missing'):
                swap.stage_confirmation(src, swap.digest(src), dst, dist, keep_cli=True)
            permanent = preflight + b'--confirm-permanent-switch='
            src.write_bytes(permanent)
            swap.stage_confirmation(src, swap.digest(src), dst, dist, keep_cli=True)
            self.assertEqual(dst.read_bytes(), permanent)
            with self.assertRaisesRegex(ValueError, 'installed return CLI missing'):
                swap.stage_confirmation(src, swap.digest(src), dst, dist, keep_cli=True, return_installed=True)
            returning = permanent + b'migrate-manual-return-installed'
            src.write_bytes(returning)
            swap.stage_confirmation(src, swap.digest(src), dst, dist, keep_cli=True, return_installed=True)
            self.assertEqual(dst.read_bytes(), returning)
            with self.assertRaisesRegex(ValueError, 'not in keep mode'):
                swap.stage_confirmation(src, swap.digest(src), dst, dist, return_installed=True)
            src.write_bytes(good)
            symlink = src.with_name('link')
            symlink.symlink_to(src)
            with self.assertRaises(ValueError):
                swap.stage_confirmation(symlink, digest, dst, dist)
            with self.assertRaises(ValueError):
                swap.stage_confirmation(src, '0'*64, dst, dist)
            for invalid in [good[1:], good.replace(command, b''), good + b'test-manual-recover',
                            good.replace(b'\xb7\x00', b'>\x00'), *(good.replace(p.encode(), b'') for p in pins)]:
                src.write_bytes(invalid)
                with self.assertRaises(ValueError):
                    swap.stage_confirmation(src, swap.digest(src), dst, dist)

    def test_confirmation_cli_requires_paired_pins_and_wan(self):
        helper = ['--confirm-helper', '/tmp/profile']
        digest = ['--confirm-sha', 'a'*64]
        for extra in (helper+digest, ['--internet', *helper], ['--internet', *digest],
                      ['--clean-install', *helper, *digest], ['--internet-preflight-only', *helper, *digest],
                      ['--internet', *helper, '--confirm-sha', 'a'*63],
                      ['--internet', '--confirm-helper', 'relative', *digest]):
            args = ['swap', '/tmp', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)

    def test_watch_process_requires_live_parent_and_bound_helper(self):
        helper = ['--internet', '--confirm-helper', '/tmp/profile', '--confirm-sha', 'a'*64]
        for extra in ([], ['--internet'], [*helper, '--kill-active'], [*helper, '--watch-source-sha', 'b'*64]):
            args = ['swap', '/tmp', '--watch-process-sha', 'c'*64, *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)

    def test_trial_cli_needs_complete_ordered_evidence(self):
        blocked = 'ARM_TRIAL_BLOCKED router=3 lan=0 rejected=7'
        verified = 'ARM_TRIAL_VERIFIED router=9 forwarded=6 delivered=3 direct=3 rejected=0'
        events = ['ARM_SWAP_LEGACY_READY', 'ARM_TRIAL_PREPARED', 'ARM_TRIAL_CONSENT_REFUSED', blocked,
                  'ARM_TRIAL_UNTOUCHED', verified, 'ARM_SWAP_RECOVERED', 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']
        self.exercise(events, confirm=True, trial_cli=True)
        for i in range(len(events)):
            with self.subTest(missing=events[i]), self.assertRaises(ValueError):
                self.exercise(events[:i] + events[i+1:], confirm=True, trial_cli=True)
        for wrong in [events + [verified], transcript(), events[:3] + [verified] + events[4:5] + [blocked] + events[6:]]:
            with self.assertRaises(ValueError):
                self.exercise(wrong, confirm=True, trial_cli=True)
        for old, new in [('router=9', 'router=5'), ('delivered=3', 'delivered=1'), ('direct=3', 'direct=1'),
                         ('forwarded=6', 'forwarded=3'), ('rejected=0', 'rejected=1'), ('lan=0', 'lan=1'),
                         ('rejected=7', 'rejected=2'), ('router=3', 'router=0')]:
            with self.subTest(field=old), self.assertRaises(ValueError):
                self.exercise([x.replace(old, new) for x in events], confirm=True, trial_cli=True)
        for options in ({'kill': True}, {'online': False}, {'watch_process': True}, {'status': '1'}):
            with self.assertRaises(ValueError):
                self.exercise(events, confirm=True, trial_cli=True, **options)
        with self.assertRaises(ValueError):
            self.exercise(events, trial_cli=True)

    def trial_kill_transcript(self):
        return ['ARM_SWAP_LEGACY_READY', 'ARM_TRIAL_PREPARED', 'ARM_TRIAL_CONSENT_REFUSED',
                'ARM_TRIAL_BLOCKED router=3 lan=0 rejected=7', 'ARM_TRIAL_UNTOUCHED',
                'ARM_TRIAL_ACTIVE controller=123 watcher=124 router=6 forwarded=3 delivered=1 direct=1 rejected=0',
                'ARM_TRIAL_KILLED controller=123 status=137', 'ARM_TRIAL_CHECKING watcher=124',
                'ARM_SWAP_RECOVERED', 'ARM_CONFIRM_ID_REFUSED', 'ARM_CONFIRM_BLOCKED router=3 lan=0 rejected=7',
                'ARM_CONFIRM_VERIFIED router=3 lan=3 rejected=0', 'ARM_CONFIRM_REPEAT_REFUSED',
                'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']

    def test_trial_cli_kill_needs_complete_ordered_evidence(self):
        events = self.trial_kill_transcript()
        opts = dict(confirm=True, trial_cli=True, kill=True)
        self.exercise(events, **opts)
        for i, line in enumerate(events):
            for wrong in (events[:i] + events[i+1:], events[:i] + [line] + events[i:]):
                with self.subTest(line=line, length=len(wrong)), self.assertRaises(ValueError):
                    self.exercise(wrong, **opts)
            if i + 1 < len(events):
                with self.subTest(swapped=line), self.assertRaises(ValueError):
                    self.exercise(events[:i] + events[i:i+2][::-1] + events[i+2:], **opts)
        for wrong in (events[:5], events + ['ARM_SWAP_PASS'], events + ['ARM_SWAP_RESULT:0'],
                      events[:5] + ['ARM_TRIAL_VERIFIED router=9 forwarded=6 delivered=3 direct=3 rejected=0'] + events[8:]):
            with self.assertRaises(ValueError):
                self.exercise(wrong, **opts)
        for invalid in ({'status': '1'}, {'kill': False}, {'online': False},
                        {'confirm': False}, {'watch_process': True}):
            with self.subTest(options=invalid), self.assertRaises(ValueError):
                self.exercise(events, **(opts | invalid))

    def test_trial_cli_kill_requires_result_after_pass(self):
        events = self.trial_kill_transcript()
        for lines, result, error in (
                (events, swap.pexpect.EOF('early EOF'), 'guest console EOF'),
                (events[:8] + ['ARM_SWAP_RESULT:0'] + events[8:], 0, 'guest result before complete trial evidence')):
            with self.subTest(error=error), patch.object(swap.pexpect, 'spawn') as spawn, \
                    patch.object(swap.sp, 'check_output', return_value=''), \
                    contextlib.redirect_stdout(io.StringIO()):
                guest = spawn.return_value
                guest.expect.side_effect = [0, 0, result, 0]
                guest.match.group.return_value = '0'

                def console(line):
                    if 'setup.sh' in line:
                        guest.logfile_read.write('\r\n'.join(lines + ['']))

                guest.sendline.side_effect = console
                with self.assertRaisesRegex(ValueError, error):
                    swap.run_guest('/runtime', '/os', '/kit', True, internet=True, confirm=True, trial_cli=True)
                guest.close.assert_called_once_with(force=True)

    def test_trial_cli_kill_checks_pid_links_and_path_counts(self):
        events = self.trial_kill_transcript()
        opts = dict(confirm=True, trial_cli=True, kill=True)
        for controller, watcher in ((2, 4194304), (4194304, 2)):
            boundary = [line.replace('controller=123', f'controller={controller}')
                        .replace('watcher=124', f'watcher={watcher}') for line in events[5:8]]
            boundary[0] = boundary[0].replace('router=6 forwarded=3', 'router=4 forwarded=2')
            self.exercise(events[:5] + boundary + events[8:], **opts)
        for i, old, substitutions in (
                (3, 'lan=0', ('lan=1',)), (3, 'rejected=7', ('rejected=2',)),
                (3, 'router=3', ('router=1',)),
                (5, 'controller=123', ('controller=0', 'controller=1', 'controller=4194305', 'controller=0123',
                                       'controller=+123', 'controller=\u0661\u0662\u0663', 'controller=124')),
                (5, 'watcher=124', ('watcher=0', 'watcher=1', 'watcher=4194305', 'watcher=0124')),
                (5, 'router=6', ('router=3', 'router=\u0666', 'router=100000')),
                (5, 'forwarded=3', ('forwarded=1',)), (5, 'delivered=1', ('delivered=0',)),
                (5, 'direct=1', ('direct=0',)), (5, 'rejected=0', ('rejected=1', 'rejected=00')),
                (6, 'controller=123', ('controller=124', 'controller=0123')),
                (6, 'status=137', ('status=0', 'status=0137')),
                (7, 'watcher=124', ('watcher=123', 'watcher=0124'))):
            for new in substitutions:
                with self.subTest(field=old, replacement=new), self.assertRaises(ValueError):
                    self.exercise(events[:i] + [events[i].replace(old, new)] + events[i+1:], **opts)
        for i in range(5, 8):
            line = events[i]
            for wrong in (' ' + line, 'trial.go:10: ' + line, line + ' extra=1',
                          line.replace(' ', '\r ', 1), line.split()[0]):
                with self.subTest(malformed=wrong), self.assertRaises(ValueError):
                    self.exercise(events[:i] + [wrong] + events[i+1:], **opts)

    def test_trial_cli_requires_bound_helper_and_own_watcher(self):
        wan = ['--internet']
        helper = ['--confirm-helper', '/tmp/profile']
        digest = ['--confirm-sha', 'a'*64]
        pins = helper + digest
        for mode in ([], ['--kill-active']):
            for extra in ([], wan, pins, wan + helper, wan + digest,
                          [*wan, *pins, '--watch-source-sha', 'b'*64],
                          [*wan, *pins, '--watch-process-sha', 'b'*64]):
                args = ['swap', '/tmp', '--trial-cli', *mode, *extra]
                with self.subTest(mode=mode, extra=extra), patch.object(swap.sys, 'argv', args), \
                        contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                    swap.main()
                self.assertEqual(exc.exception.code, 2)
            args = ['swap', '/tmp', '--trial-cli', *mode, *wan, *pins]
            with self.subTest(mode=mode), patch.object(swap.sys, 'argv', args), \
                    patch.object(swap.Path, 'cwd', side_effect=ValueError('arguments accepted')), \
                    self.assertRaisesRegex(ValueError, 'arguments accepted'):
                swap.main()

    def trial_lan_failure_transcript(self):
        return ['ARM_SWAP_LEGACY_READY', 'ARM_TRIAL_PREPARED', 'ARM_TRIAL_CONSENT_REFUSED',
                'ARM_TRIAL_BLOCKED router=3 lan=0 rejected=7', 'ARM_TRIAL_UNTOUCHED',
                'ARM_TRIAL_LAN_DENIED router=3 ingress=3 delivered=3 rejected=3 forwarded=0 direct=0 escaped=0',
                'ARM_TRIAL_LAN_RETURN router=3 lan=3 rejected=0',
                'ARM_TRIAL_LAN_RESULT status=1 error=trial_connectivity_unverified before_verified=true '
                'trial_verified=false return_verified=true install_authorized=false',
                'ARM_SWAP_RECOVERED', 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']

    def test_active_lan_failure_requires_complete_ordered_evidence(self):
        events = self.trial_lan_failure_transcript()
        opts = dict(confirm=True, trial_cli=True, fail_active_lan=True)
        self.exercise(events, **opts)
        for i, line in enumerate(events):
            for wrong in (events[:i] + events[i+1:], events[:i] + [line] + events[i:]):
                with self.subTest(line=line, length=len(wrong)), self.assertRaises(ValueError):
                    self.exercise(wrong, **opts)
            if i + 1 < len(events):
                with self.subTest(swapped=line), self.assertRaises(ValueError):
                    self.exercise(events[:i] + events[i:i+2][::-1] + events[i+2:], **opts)
        with self.assertRaisesRegex(ValueError, 'guest result before complete trial evidence'):
            self.exercise(events, result_at=len(events)-1, **opts)
        with self.assertRaisesRegex(ValueError, 'duplicate guest result'):
            self.exercise(events + ['ARM_SWAP_RESULT:0'], **opts)
        with self.assertRaisesRegex(ValueError, 'guest rc=1'):
            self.exercise(events, status='1', **opts)
        with self.assertRaises(ValueError):
            self.exercise(events, confirm=True, trial_cli=True)

    def test_active_lan_failure_checks_counts_and_no_leakage(self):
        events = self.trial_lan_failure_transcript()
        opts = dict(confirm=True, trial_cli=True, fail_active_lan=True)
        self.exercise(events[:5] + [
            'ARM_TRIAL_LAN_DENIED router=2 ingress=99999 delivered=99999 rejected=2 forwarded=0 direct=0 escaped=0',
            'ARM_TRIAL_LAN_RETURN router=99999 lan=2 rejected=0',
        ] + events[7:], **opts)
        for i, fields in ((5, ('router', 'ingress', 'delivered', 'rejected')), (6, ('router', 'lan'))):
            for field in fields:
                for invalid in ('1', '100000', '+3', '\u0663'):
                    wrong = events.copy()
                    wrong[i] = wrong[i].replace(f'{field}=3', f'{field}={invalid}')
                    with self.subTest(line=i, field=field, value=invalid), self.assertRaises(ValueError):
                        self.exercise(wrong, **opts)
        for i, old, new in ((5, 'delivered=3', 'delivered=2'), (5, 'forwarded=0', 'forwarded=1'),
                            (5, 'direct=0', 'direct=1'), (5, 'escaped=0', 'escaped=1'),
                            (6, 'rejected=0', 'rejected=1'), (6, 'rejected=0', 'rejected=00')):
            wrong = events.copy()
            wrong[i] = wrong[i].replace(old, new)
            with self.subTest(value=new), self.assertRaises(ValueError):
                self.exercise(wrong, **opts)

    def test_active_lan_failure_requires_exact_evidence_lines_and_status(self):
        events = self.trial_lan_failure_transcript()
        opts = dict(confirm=True, trial_cli=True, fail_active_lan=True)
        for i in range(5, 8):
            line = events[i]
            for wrong in (' ' + line, 'trial.go:10: ' + line, line + ' extra=1',
                          line.replace(' ', '\r ', 1), line.rsplit(' ', 1)[0], line.split()[0]):
                with self.subTest(malformed=wrong), self.assertRaises(ValueError):
                    self.exercise(events[:i] + [wrong] + events[i+1:], **opts)
        for old, new in (('status=1', 'status=0'), ('status=1', 'status=01'),
                         ('error=trial_connectivity_unverified', 'error=return_connectivity_unverified'),
                         ('before_verified=true', 'before_verified=false'), ('trial_verified=false', 'trial_verified=true'),
                         ('return_verified=true', 'return_verified=false'), ('install_authorized=false', 'install_authorized=true')):
            with self.subTest(value=new), self.assertRaises(ValueError):
                self.exercise(events[:7] + [events[7].replace(old, new)] + events[8:], **opts)

    def test_active_lan_failure_rejects_incompatible_guest_modes_before_spawn(self):
        opts = dict(internet=True, confirm=True, trial_cli=True, fail_active_lan=True)
        for invalid in ({'internet': False}, {'confirm': False}, {'trial_cli': False}, {'kill_active': True},
                        {'watch_process': True}, {'internet_preflight': True}, {'installer_preflight': True},
                        {'clean': True}):
            with self.subTest(options=invalid), patch.object(swap.pexpect, 'spawn') as spawn:
                with self.assertRaisesRegex(ValueError, 'active LAN failure requires'):
                    swap.run_guest('/runtime', '/os', '/kit', **({'kill_active': False} | opts | invalid))
                spawn.assert_not_called()

    def test_active_lan_failure_cli_requires_online_trial_and_bound_helper(self):
        wan = ['--internet']
        trial = ['--trial-cli']
        helper = ['--confirm-helper', '/tmp/profile']
        digest = ['--confirm-sha', 'a'*64]
        valid = wan + trial + helper + digest
        for extra in ([], trial + helper + digest, wan + helper + digest, wan + trial,
                      wan + trial + helper, wan + trial + digest,
                      wan + trial + ['--confirm-helper', 'relative'] + digest,
                      wan + trial + helper + ['--confirm-sha', 'a'*63],
                      valid + ['--kill-active'], valid + ['--watch-source-sha', 'b'*64],
                      valid + ['--watch-process-sha', 'b'*64],
                      valid + ['--internet-preflight-only'], valid + ['--installer-preflight-only'],
                      valid + ['--clean-install']):
            args = ['swap', '/tmp', '--fail-active-lan', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)
        args = ['swap', '/tmp', '--fail-active-lan', *valid]
        with patch.object(swap.sys, 'argv', args), \
                patch.object(swap.Path, 'cwd', side_effect=ValueError('arguments accepted')), \
                self.assertRaisesRegex(ValueError, 'arguments accepted'):
            swap.main()

    def test_delayed_lan_return_requires_complete_ordered_evidence(self):
        events = self.trial_lan_failure_transcript()
        events.insert(6, 'ARM_TRIAL_RETURN_DELAY router=3 lan=0 rejected=7 seconds=14 checking=1')
        opts = dict(confirm=True, trial_cli=True, fail_active_lan=True, delay_return_lan=True)
        self.exercise(events, **opts)
        for i, line in enumerate(events):
            variants = [('missing', events[:i] + events[i+1:]),
                        ('duplicate', events[:i] + [line] + events[i:])]
            if i + 1 < len(events):
                variants.append(('swapped', events[:i] + events[i:i+2][::-1] + events[i+2:]))
            for change, wrong in variants:
                with self.subTest(line=line, change=change), self.assertRaises(ValueError):
                    self.exercise(wrong, **opts)
        for i, old, new in ((5, 'delivered=3', 'delivered=2'), (5, 'escaped=0', 'escaped=1'),
                            (7, 'rejected=0', 'rejected=1'),
                            (8, 'return_verified=true', 'return_verified=false'),
                            (8, 'install_authorized=false', 'install_authorized=true')):
            with self.subTest(value=new), self.assertRaises(ValueError):
                self.exercise(events[:i] + [events[i].replace(old, new)] + events[i+1:], **opts)
        with self.assertRaisesRegex(ValueError, 'guest result before complete trial evidence'):
            self.exercise(events, result_at=len(events)-1, **opts)
        with self.assertRaisesRegex(ValueError, 'duplicate guest result'):
            self.exercise(events + ['ARM_SWAP_RESULT:0'], **opts)
        with self.assertRaisesRegex(ValueError, 'guest rc=1'):
            self.exercise(events, status='1', **opts)

    def test_delayed_lan_return_checks_exact_marker_and_bounds(self):
        events = self.trial_lan_failure_transcript()
        opts = dict(confirm=True, trial_cli=True, fail_active_lan=True, delay_return_lan=True)
        line = 'ARM_TRIAL_RETURN_DELAY router=3 lan=0 rejected=7 seconds=14 checking=1'
        for router, rejected, seconds in (('2', '99999', '13'), ('99999', '3', '179'),
                                          ('00002', '00003', '99'), ('3', '7', '100')):
            marker = f'ARM_TRIAL_RETURN_DELAY router={router} lan=0 rejected={rejected} seconds={seconds} checking=1'
            with self.subTest(marker=marker):
                self.exercise(events[:6] + [marker] + events[6:], **opts)
        for old, values in (
                ('router=3', ('router=1', 'router=00001', 'router=100000', 'router=+3', 'router=-3', 'router=\u0663')),
                ('rejected=7', ('rejected=2', 'rejected=00002', 'rejected=100000', 'rejected=+7', 'rejected=-7',
                                'rejected=\u0667')),
                ('seconds=14', ('seconds=12', 'seconds=180', 'seconds=014', 'seconds=+14', 'seconds=-14',
                                'seconds=\u0661\u0664')),
                ('lan=0', ('lan=1', 'lan=00')), ('checking=1', ('checking=0', 'checking=01'))):
            for new in values:
                with self.subTest(value=new), self.assertRaises(ValueError):
                    self.exercise(events[:6] + [line.replace(old, new)] + events[6:], **opts)
        for wrong in (' ' + line, line + ' ', 'trial.go:10: ' + line, line + ' extra=1',
                      line.replace(' ', '\r ', 1), line.replace(' ', '  ', 1), line.rsplit(' ', 1)[0],
                      line.split()[0], line.replace('lan=0 rejected=7', 'rejected=7 lan=0')):
            with self.subTest(malformed=wrong), self.assertRaises(ValueError):
                self.exercise(events[:6] + [wrong] + events[6:], **opts)

    def test_return_delay_marker_is_rejected_in_other_modes(self):
        marker = 'ARM_TRIAL_RETURN_DELAY router=3 lan=0 rejected=7 seconds=14 checking=1'
        trial = ['ARM_SWAP_LEGACY_READY', 'ARM_TRIAL_PREPARED', 'ARM_TRIAL_CONSENT_REFUSED',
                 'ARM_TRIAL_BLOCKED router=3 lan=0 rejected=7', 'ARM_TRIAL_UNTOUCHED',
                 'ARM_TRIAL_VERIFIED router=9 forwarded=6 delivered=3 direct=3 rejected=0',
                 'ARM_SWAP_RECOVERED', 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']
        for events, i, opts in (
                (self.trial_lan_failure_transcript(), 6, dict(confirm=True, trial_cli=True, fail_active_lan=True)),
                (self.trial_kill_transcript(), 8, dict(confirm=True, trial_cli=True, kill=True)),
                (trial, 6, dict(confirm=True, trial_cli=True)),
                (transcript(), 6, {}),
                (transcript(online=False), 6, dict(online=False))):
            with self.subTest(options=opts):
                self.exercise(events, **opts)
                with self.assertRaises(ValueError):
                    self.exercise(events[:i] + [marker] + events[i:], **opts)

    def test_delayed_lan_return_rejects_incompatible_guest_modes_before_spawn(self):
        opts = dict(kill_active=False, internet=True, confirm=True, trial_cli=True,
                    fail_active_lan=True, delay_return_lan=True)
        for invalid in ({'fail_active_lan': False}, {'internet': False}, {'confirm': False}, {'trial_cli': False},
                        {'kill_active': True}, {'watch_process': True}, {'internet_preflight': True},
                        {'installer_preflight': True}, {'clean': True}, {'keep_cli': True},
                        {'return_installed': True}, {'fail_vpn_exit': True}, {'sequence': True}):
            with self.subTest(options=invalid), patch.object(swap.pexpect, 'spawn') as spawn:
                with self.assertRaises(ValueError):
                    swap.run_guest('/runtime', '/os', '/kit', **(opts | invalid))
                spawn.assert_not_called()

    def test_delayed_lan_return_cli_requires_full_active_lan_failure_mode(self):
        wan = ['--internet']
        trial = ['--trial-cli']
        failure = ['--fail-active-lan']
        helper = ['--confirm-helper', '/tmp/profile']
        digest = ['--confirm-sha', 'a'*64]
        required = (wan, trial, failure, helper, digest)
        valid = wan + trial + failure + helper + digest
        incomplete = [[arg for part in required if part != omitted for arg in part] for omitted in required]
        for extra in ([], *incomplete,
                      wan + trial + failure + ['--confirm-helper', 'relative'] + digest,
                      wan + trial + failure + helper + ['--confirm-sha', 'a'*63],
                      *(valid + flags for flags in (
                          ['--kill-active'], ['--keep-cli'], ['--return-installed'], ['--trial-then-keep'],
                          ['--fail-vpn-exit'], ['--watch-source-sha', 'b'*64], ['--watch-process-sha', 'b'*64],
                          ['--internet-preflight-only'], ['--installer-preflight-only'], ['--clean-install']))):
            args = ['swap', '/tmp', '--delay-return-lan', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    patch.object(swap.Path, 'cwd', side_effect=AssertionError('unexpected workspace access')), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)
        for extra in (valid, valid + ['--isolated-bridge']):
            args = ['swap', '/tmp', '--delay-return-lan', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    patch.object(swap.Path, 'cwd', side_effect=ValueError('arguments accepted')), \
                    self.assertRaisesRegex(ValueError, 'arguments accepted'):
                swap.main()

    def test_keep_cli_reboots_once_and_requires_both_ordered_phases(self):
        first = ['ARM_SWAP_LEGACY_READY', 'ARM_TRIAL_PREPARED', 'ARM_TRIAL_CONSENT_REFUSED',
                 'ARM_TRIAL_BLOCKED router=2 lan=0 rejected=3', 'ARM_TRIAL_UNTOUCHED',
                 'ARM_TRIAL_VERIFIED router=4 forwarded=2 delivered=2 direct=2 rejected=0',
                 'ARM_KEEP_INSTALLED', 'ARM_KEEP_BOOT_READY', 'ARM_SWAP_PASS', 'ARM_SWAP_RESULT:0']
        second = ['ARM_KEEP_REBOOTED', 'ARM_KEEP_SERVICES_OK', 'ARM_KEEP_ROUTER_OK', 'ARM_KEEP_LAN_OK',
                  'ARM_KEEP_BOOT_PASS', 'ARM_BOOT_RESULT:0']

        returned = ['ARM_RETURN_FIXTURES_OK', 'ARM_RETURN_CONSENT_REFUSED',
                    'ARM_RETURN_VERIFIED router=3 lan=3 rejected=0',
                    'ARM_RETURN_RESTORED', 'ARM_RETURN_CLOSED', 'ARM_RETURN_PASS', 'ARM_RETURN_RESULT:0']

        def run(install, boot, returning=None, *, reboot_prompt=0, sequence=False):
            with patch.object(swap.pexpect, 'spawn') as spawn, \
                    patch.object(swap.sp, 'check_output', return_value=''), \
                    contextlib.redirect_stdout(io.StringIO()):
                guest = spawn.return_value
                guest.expect.side_effect = [0, 0, 0, reboot_prompt, 0, 0] + [0] * (1 if returning is None else 2)
                guest.match.group.return_value = '0'

                def console(line):
                    if 'setup.sh' in line:
                        if ' return-installed;' in line:
                            output = returning
                        elif 'verify-boot' in line:
                            output = boot
                        else:
                            output = install
                        raw = '\r\n'.join([*output, ''])
                        for pos in range(0, len(raw), 17):
                            guest.logfile_read.write(raw[pos:pos+17])

                guest.sendline.side_effect = console
                try:
                    swap.run_guest('/runtime', '/os', '/kit', False, internet=True, confirm=True,
                                   trial_cli=True, keep_cli=True, return_installed=returning is not None,
                                   sequence=sequence)
                finally:
                    if boot != second:
                        self.assertFalse(any('setup.sh return-installed;' in arg.args[0]
                                             for arg in guest.sendline.call_args_list))
                    spawn.assert_called_once()
                    guest.close.assert_called_once_with(force=True)
                mount = 'mount -t ext4 -o ro,noload,nodev,nosuid,exec /dev/vda /mnt'
                commands = [call(''), call(f'sleep 8; {mount} && sh /mnt/setup.sh; echo ARM_SWAP_RESULT:$?'),
                            call('cd /; sync; reboot'), call(''),
                            call(f'{mount} && sh /mnt/setup.sh verify-boot; echo ARM_BOOT_RESULT:$?')]
                if returning is not None:
                    commands.append(call('sh /mnt/setup.sh return-installed; echo ARM_RETURN_RESULT:$?'))
                    self.assertEqual(guest.expect.call_args_list[6].kwargs, {'timeout': 1200})
                self.assertEqual(guest.sendline.call_args_list, commands + [call('cd /; sync; poweroff')])
                self.assertEqual(guest.expect.call_args_list[3:5], guest.expect.call_args_list[:2])
                self.assertEqual(guest.expect.call_args_list[5].kwargs, {'timeout': 400})
                args = spawn.call_args.args[1]
                self.assertNotIn('-no-reboot', args)
                self.assertIn('file=/root.img,format=raw,if=none,id=os,snapshot=on', args)
                self.assertIn('file=/data.img,format=raw,if=none,id=kit,readonly=on', args)
                for volume in ('/runtime:/vm:ro', '/os:/root.img:ro', '/kit:/data.img:ro'):
                    self.assertIn(volume, args)

        run(first, second)
        run(first, second, returned)
        prior = ['ARM_TRIAL_VERIFIED router=9 forwarded=6 delivered=3 direct=3 rejected=0',
                 'ARM_PRIOR_CLOSED', 'ARM_PRIOR_RETIRED', 'ARM_NEXT_PREPARED']
        run(first[:5] + prior + first[5:], second, returned, sequence=True)
        for i in range(len(prior)):
            for broken in (prior[:i] + prior[i+1:], prior[:i] + prior[i:] + [prior[i]],
                           prior[:i] + [' ' + prior[i]] + prior[i+1:]):
                with self.subTest(sequence=broken), self.assertRaises(ValueError):
                    run(first[:5] + broken + first[5:], second, returned, sequence=True)
        with self.assertRaisesRegex(ValueError, 'incorrect trial path counts'):
            run(first[:5] + [first[5]] + prior[1:] + first[5:], second, returned, sequence=True)
        for i, line in enumerate(returned):
            variants = [returned[:i] + returned[i+1:], returned[:i] + [line] + returned[i:]]
            if i + 1 < len(returned):
                variants.append(returned[:i] + returned[i:i+2][::-1] + returned[i+2:])
            for wrong in variants:
                with self.subTest(return_line=line, wrong=wrong), self.assertRaises(ValueError):
                    run(first, second, wrong)
        for wrong in ('ARM_RETURN_VERIFIED router=1 lan=3 rejected=0',
                      'ARM_RETURN_VERIFIED router=3 lan=1 rejected=0',
                      'ARM_RETURN_VERIFIED router=3 lan=3 rejected=1',
                      ' ARM_RETURN_VERIFIED router=3 lan=3 rejected=0'):
            with self.subTest(wrong=wrong), self.assertRaisesRegex(ValueError, 'invalid installed return path counts'):
                run(first, second, returned[:2] + [wrong] + returned[3:])
        with self.assertRaisesRegex(ValueError, 'guest return failed; rc=1, markers=17'):
            run(first, second, returned[:3] + ['ARM_RETURN_RESULT:1'])
        for malformed in ('01', '00', ' 0', '0 tail', '0\r0'):
            with self.assertRaisesRegex(ValueError, 'invalid guest return result'):
                run(first, second, returned[:-1] + ['ARM_RETURN_RESULT:' + malformed])
        for wrong in (second[:-2] + second[-1:], second[:-1] + ['ARM_BOOT_RESULT:1'], second + returned):
            with self.subTest(boot=wrong), self.assertRaises(ValueError):
                run(first, wrong, returned)
        for phase in (first, second):
            for i, line in enumerate(phase):
                variants = [phase[:i] + phase[i+1:], phase[:i] + [line] + phase[i:]]
                if i + 1 < len(phase):
                    variants.append(phase[:i] + phase[i:i+2][::-1] + phase[i+2:])
                for wrong in variants:
                    with self.subTest(line=line, wrong=wrong), self.assertRaises(ValueError):
                        run(wrong, second) if phase is first else run(first, wrong)
        for old, new in (('router=4', 'router=3'), ('forwarded=2', 'forwarded=1'),
                         ('delivered=2', 'delivered=1'), ('direct=2', 'direct=1'), ('rejected=0', 'rejected=1')):
            with self.subTest(field=old), self.assertRaisesRegex(ValueError, 'incorrect trial path counts'):
                run(first[:5] + [first[5].replace(old, new)] + first[6:], second)
        for install, boot in ((first[:-1] + ['ARM_SWAP_RESULT:1'], second),
                              (first, second[:-1] + ['ARM_BOOT_RESULT:1']), (first + second, [])):
            with self.assertRaises(ValueError):
                run(install, boot)
        with self.assertRaisesRegex(ValueError, 'guest console TIMEOUT'):
            run(first, second, reboot_prompt=swap.pexpect.TIMEOUT('no second prompt'))

    def test_keep_cli_requires_online_trial_and_bound_helper(self):
        valid = ['--internet', '--trial-cli', '--confirm-helper', '/tmp/profile', '--confirm-sha', 'a'*64]
        for extra in (valid[1:], valid[:1] + valid[2:], valid[:-2], valid[:2] + valid[-2:],
                      *[valid + [flag] for flag in ('--kill-active', '--fail-active-lan', '--clean-install',
                                                   '--internet-preflight-only', '--installer-preflight-only')],
                      valid + ['--watch-source-sha', 'b'*64], valid + ['--watch-process-sha', 'b'*64]):
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', ['swap', '/tmp', '--keep-cli', *extra]), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)
        with patch.object(swap.sys, 'argv', ['swap', '/tmp', '--keep-cli', *valid]), \
                patch.object(swap.Path, 'cwd', side_effect=ValueError('arguments accepted')), \
                self.assertRaisesRegex(ValueError, 'arguments accepted'):
            swap.main()

    def test_return_installed_requires_keep_online_trial_and_bound_helper(self):
        valid = ['--keep-cli', '--internet', '--trial-cli', '--confirm-helper', '/tmp/profile', '--confirm-sha', 'a'*64]
        for extra in (valid[1:], valid[:1] + valid[2:], valid[:2] + valid[3:], valid[:-2],
                      valid[:3] + valid[-2:], valid + ['--kill-active'], valid + ['--fail-active-lan'],
                      valid + ['--watch-source-sha', 'b'*64], valid + ['--watch-process-sha', 'b'*64],
                      valid + ['--internet-preflight-only'], valid + ['--installer-preflight-only'],
                      valid + ['--clean-install']):
            args = ['swap', '/tmp', '--return-installed', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)
        with patch.object(swap.sys, 'argv', ['swap', '/tmp', '--return-installed', *valid]), \
                patch.object(swap.Path, 'cwd', side_effect=ValueError('arguments accepted')), \
                self.assertRaisesRegex(ValueError, 'arguments accepted'):
            swap.main()
        for flag in ('keep_cli', 'internet', 'trial_cli', 'confirm'):
            opts = dict(keep_cli=True, internet=True, trial_cli=True, confirm=True, return_installed=True)
            opts[flag] = False
            with self.subTest(flag=flag), patch.object(swap.pexpect, 'spawn') as spawn, \
                    self.assertRaisesRegex(ValueError, 'installed return requires'):
                swap.run_guest('/runtime', '/os', '/kit', False, **opts)
            spawn.assert_not_called()

    def test_trial_then_keep_requires_full_return(self):
        valid = ['--internet', '--trial-cli', '--keep-cli', '--confirm-helper', '/tmp/profile', '--confirm-sha', 'a'*64]
        for extra in ([], valid, ['--return-installed'], ['--return-installed', *valid[1:]],
                      ['--return-installed', *valid, '--fail-vpn-exit']):
            args = ['swap', '/tmp', '--trial-then-keep', *extra]
            with self.subTest(extra=extra), patch.object(swap.sys, 'argv', args), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit) as exc:
                swap.main()
            self.assertEqual(exc.exception.code, 2)
        with patch.object(swap.sys, 'argv', ['swap', '/tmp', '--trial-then-keep', '--return-installed', *valid]), \
                patch.object(swap.Path, 'cwd', side_effect=ValueError('arguments accepted')), \
                self.assertRaisesRegex(ValueError, 'arguments accepted'):
            swap.main()
        with patch.object(swap.pexpect, 'spawn') as spawn, self.assertRaisesRegex(ValueError, 'sequence requires'):
            swap.run_guest('/runtime', '/os', '/kit', False, internet=True, confirm=True,
                           trial_cli=True, keep_cli=True, sequence=True)
        spawn.assert_not_called()

    def test_controlled_outage_only(self):
        lines = [evidence(phase, role) for phase in ('BASELINE', 'BLOCKED', 'RESTORED')
                 for role in ('ROUTER', 'LAN')] + ['ARM_WAN_PREFLIGHT_PASS']
        self.exercise(lines, preflight=True, online=False)
        with self.assertRaises(ValueError):
            self.exercise(lines[:-1], preflight=True, online=False)
        for index in (2, 3):
            wrong = lines.copy()
            old, new = ('true', 'false') if index == 2 else ('false', 'true')
            wrong[index] = wrong[index].replace('https=' + old, 'https=' + new)
            with self.assertRaises(ValueError):
                self.exercise(wrong, preflight=True, online=False)
        with self.assertRaises(ValueError):
            self.exercise(lines, preflight=True, online=False, kill=True)

    def test_incomplete_or_replayed_evidence(self):
        lines = transcript()
        for i, line in enumerate(lines):
            with self.subTest(missing=line), self.assertRaises(ValueError):
                self.exercise(lines[:i] + lines[i+1:])
        with self.assertRaises(ValueError):
            self.exercise(lines, status='1')
        with self.assertRaises(ValueError):
            self.exercise([lines[0], *lines])
        with self.assertRaises(ValueError):
            self.exercise([lines[1], lines[0], *lines[2:]])

    def test_wan_belongs_to_the_asserted_phase(self):
        lines = transcript()
        probes = [line for line in lines if line.startswith('ARM_WAN_')]
        swap_only = [line for line in lines if line not in probes]
        for wrong in (probes + swap_only, swap_only + probes, lines + ['ARM_SWAP_PASS'],
                      lines + ['ARM_SWAP_KILLED_ACTIVE'], lines + ['ARM_WAN_PREFLIGHT_PASS']):
            with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                self.exercise(wrong)

    def test_invalid_active_lan(self):
        lines = transcript()
        i = lines.index(evidence('ACTIVE', 'LAN'))
        for old, new in (('dns=true', 'dns=3'), ('https=true', 'https=false'), ('syn=3', 'syn=1'),
                         ('syn=3', 'syn=0'), ('dns=true https=true syn=3', '')):
            with self.subTest(replacement=new), self.assertRaises(ValueError):
                self.exercise(lines[:i] + [lines[i].replace(old, new)] + lines[i+1:])


if __name__ == '__main__':
    unittest.main()
