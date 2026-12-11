import { describe, expect, it } from 'vitest';
import {
	ETA_SMOOTHING,
	ETA_STALL_MS,
	ETA_REFRESH_MS,
	ETA_START,
	ETA_WARMUP_MS,
	forecast,
	stepEta,
	type EtaState
} from './eta.ts';

const KB = 1024;
const MB = 1024 * KB;

/**
 * Drives an upload on a fake clock: `files` sizes sent in order, `parallel`
 * at a time, each taking `fixedMs` plus its bytes at `bytesPerSec`. Returns
 * what the panel would show at each tick (every 250 ms), with the true
 * seconds left at that moment.
 */
function run(
	files: number[],
	opts: { fixedMs: number; bytesPerSec: number; parallel?: number; untilMs?: number }
) {
	const parallel = opts.parallel ?? 1;
	// When each file ends, by a simple line of `parallel` lanes.
	const lanes = Array.from({ length: parallel }, () => 0);
	const spans = files.map((size) => {
		const lane = lanes.indexOf(Math.min(...lanes));
		const start = lanes[lane];
		const end = start + opts.fixedMs + (size / opts.bytesPerSec) * 1000;
		lanes[lane] = end;
		return { size, start, end };
	});
	const finish = Math.max(...lanes);
	let state: EtaState = ETA_START;
	const seen: { t: number; shown: number | null; truth: number }[] = [];
	for (let t = 0; t <= Math.min(finish, opts.untilMs ?? Infinity); t += 250) {
		let bytesDone = 0;
		let filesDone = 0;
		let bytesLeft = 0;
		let filesLeft = 0;
		for (const s of spans) {
			if (t >= s.end) {
				bytesDone += s.size;
				filesDone++;
				continue;
			}
			// Bytes flow after the fixed part of the file.
			const flowing = Math.max(0, t - s.start - opts.fixedMs) / 1000;
			const loaded = t < s.start ? 0 : Math.min(s.size, flowing * opts.bytesPerSec);
			bytesDone += loaded;
			bytesLeft += s.size - loaded;
			filesLeft++;
		}
		state = stepEta(state, {
			now: t,
			bytesDone,
			filesDone,
			bytesLeft,
			filesLeft,
			moving: true
		});
		seen.push({ t, shown: state.shown, truth: (finish - t) / 1000 });
	}
	return seen;
}

describe('stepEta', () => {
	it('shows nothing during the first seconds of measuring', () => {
		const seen = run(Array(200).fill(100 * KB), {
			fixedMs: 80,
			bytesPerSec: 10 * MB,
			parallel: 3
		});
		for (const s of seen.filter((s) => s.t < ETA_WARMUP_MS)) expect(s.shown).toBeNull();
		expect(seen.find((s) => s.t === ETA_WARMUP_MS + 1000)?.shown).not.toBeNull();
	});

	it('counts the fixed cost of each file, not only the bytes, for many small files', () => {
		// 1,000 files of 50 KB: 80 ms each for the requests, 5 ms for the bytes.
		const seen = run(Array(1000).fill(50 * KB), {
			fixedMs: 80,
			bytesPerSec: 10 * MB,
			parallel: 3
		});
		const at = seen.find((s) => s.t === 8000)!;
		expect(at.shown).not.toBeNull();
		// Within 15% of the truth; the bytes alone would say far less.
		expect(Math.abs(at.shown! - at.truth) / at.truth).toBeLessThan(0.15);
	});

	it('follows the bytes for one big file, which finishes no file for a long while', () => {
		const seen = run([500 * MB], { fixedMs: 80, bytesPerSec: 5 * MB });
		const at = seen.find((s) => s.t === 20_000)!;
		expect(at.shown).not.toBeNull();
		expect(Math.abs(at.shown! - at.truth) / at.truth).toBeLessThan(0.1);
	});

	it('takes the slower of the two forecasts for a mix', () => {
		// A folder as it comes: one big file every 40, among small ones.
		const files = Array.from({ length: 600 }, (_, i) => (i % 40 === 0 ? 20 * MB : 30 * KB));
		const seen = run(files, { fixedMs: 60, bytesPerSec: 8 * MB, parallel: 3 });
		const late = seen.filter((s) => s.t > 10_000 && s.truth > 3 && s.shown !== null);
		expect(late.length).toBeGreaterThan(0);
		// A big file in flight makes the rates swing: within 40%, the panel rounds to the minute.
		for (const s of late) expect(Math.abs(s.shown! - s.truth) / s.truth).toBeLessThan(0.4);
	});

	it('does not jump on every file: it changes at most every refresh, smoothly', () => {
		const seen = run(Array(1000).fill(50 * KB), {
			fixedMs: 80,
			bytesPerSec: 10 * MB,
			parallel: 3
		});
		const shown = seen.filter((s) => s.shown !== null);
		let changes = 0;
		for (let i = 1; i < shown.length; i++) {
			if (shown[i].shown !== shown[i - 1].shown) {
				changes++;
				expect(shown[i].t - shown[i - 1].t).toBeLessThanOrEqual(ETA_REFRESH_MS);
			}
		}
		const span = shown.at(-1)!.t - shown[0].t;
		expect(changes).toBeLessThanOrEqual(span / ETA_REFRESH_MS + 1);
	});

	it('forgets the time during a pause, then measures again after it', () => {
		let state: EtaState = ETA_START;
		const at = (now: number, filesDone: number, moving = true) =>
			(state = stepEta(state, {
				now,
				bytesDone: filesDone * 100 * KB,
				filesDone,
				bytesLeft: (500 - filesDone) * 100 * KB,
				filesLeft: 500 - filesDone,
				moving
			}));
		for (let t = 0; t <= 10_000; t += 500) at(t, t / 100);
		expect(state.shown).not.toBeNull();
		// Paused for a minute: nothing is shown, the minute is not counted as slowness.
		at(10_500, 100, false);
		expect(state.shown).toBeNull();
		at(70_000, 100, false);
		// Resumed: unknown during the warm-up, then the same rate as before.
		at(70_500, 100);
		expect(state.shown).toBeNull();
		for (let t = 70_500; t <= 80_000; t += 500) at(t, 100 + (t - 70_500) / 100);
		// 10 files a second, about 305 files left.
		expect(state.shown).toBeGreaterThan(25);
		expect(state.shown).toBeLessThan(36);
	});

	it('is done when no file is left', () => {
		const state = stepEta(
			{ samples: [{ time: 0, bytes: 0, files: 0 }], shown: 12, shownAt: 0, progressAt: 0 },
			{ now: 1000, bytesDone: 10, filesDone: 1, bytesLeft: 0, filesLeft: 0, moving: false }
		);
		expect(state.shown).toBeNull();
	});

	it('lets the files left win over their bytes when they are smaller than the ones sent', () => {
		// 10 s for 100 files of 500 KB (10 files/s, 5 MB/s); left: 300 files of 20 KB.
		const samples = [
			{ time: 0, bytes: 0, files: 0 },
			{ time: 10_000, bytes: 100 * 500 * KB, files: 100 }
		];
		// The bytes alone would say about 1 s; the files say 30 s.
		expect(forecast(samples, 300 * 20 * KB, 300)).toBeCloseTo(30, 5);
	});
});

describe('smoothing and stalls', () => {
	const sample = (time: number, bytes: number) => ({ time, bytes, files: 0 });

	it('moves the shown time only part of the way to the new forecast', () => {
		// 1,000 bytes a second; 60,000 bytes left means 60 s; the shown value was 100 s, 6 s ago.
		const state: EtaState = {
			samples: [sample(0, 0), sample(4000, 4000)],
			shown: 100,
			shownAt: 0,
			progressAt: 4000
		};
		const next = stepEta(state, {
			now: 6000,
			bytesDone: 6000,
			filesDone: 0,
			bytesLeft: 60_000,
			filesLeft: 1,
			moving: true
		});
		const projected = 100 - 6;
		expect(ETA_SMOOTHING).toBe(0.35);
		expect(next.shown).toBeCloseTo(projected + 0.35 * (60 - projected), 6);
	});

	it('says nothing after 10 s without a byte, and again as soon as bytes come', () => {
		let state: EtaState = {
			samples: [sample(0, 0), sample(4000, 4000)],
			shown: 50,
			shownAt: 4000,
			progressAt: 4000
		};
		const at = (now: number, bytesDone: number) =>
			stepEta(state, {
				now,
				bytesDone,
				filesDone: 0,
				bytesLeft: 60_000,
				filesLeft: 1,
				moving: true
			});
		// Nine seconds of nothing: still shown.
		state = at(4000 + ETA_STALL_MS - 1000, 4000);
		expect(state.shown).not.toBeNull();
		// Ten seconds of nothing: gone.
		state = at(4000 + ETA_STALL_MS, 4000);
		expect(state.shown).toBeNull();
		state = at(4000 + ETA_STALL_MS + 1000, 4000);
		expect(state.shown).toBeNull();
		// Bytes again: back at once.
		state = at(4000 + ETA_STALL_MS + 2000, 5000);
		expect(state.shown).not.toBeNull();
	});
});
