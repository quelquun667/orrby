import { describe, expect, it } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import type { StorageMoveState } from '#lib/api/types.ts';
import * as m from '#lib/paraglide/messages.js';
import { check, move, old, S3 } from '#lib/components/storage/move/move-fixtures.ts';
import {
	controlsOf,
	durationText,
	emptyS3,
	eraseConfirmText,
	forgetConfirmText,
	eraseProgressText,
	failedText,
	errorText,
	moveBannerText,
	oldReasonText,
	percentDone,
	prefixMissing,
	progressText,
	reasonText,
	refusalText,
	startBody,
	stateText,
	targetOf,
	targetsFor,
	viewOf,
	whereText
} from './move.ts';

/*
 * The words and the rules of the storage move screens. The tests run in the
 * base language, English.
 */
describe('state text', () => {
	const states: Array<[StorageMoveState, RegExp]> = [
		['copying', /^Copying$/],
		['catching_up', /last files/],
		['freezing', /Switching/],
		['paused', /Paused/],
		['cancelling', /Cancelling/],
		['awaiting_approval', /your approval/],
		['failed', /Failed/]
	];
	it.each(states)('says %s in words', (state, text) => {
		expect(stateText(state)).toMatch(text);
	});
});

describe('progress text', () => {
	it('gives the files, the data and the time left', () => {
		const text = progressText(move(), 'en');
		expect(text).toContain('12,400');
		expect(text).toContain('48,213');
		expect(text).toMatch(/31\sGB/);
		expect(text).toMatch(/112\sGB/);
		expect(text).toMatch(/about 18\s?m/);
	});

	it('has no time when the time left is not known', () => {
		const text = progressText(move({ secondsLeft: undefined }), 'en');
		expect(text).not.toContain('about');
		expect(text).toMatch(/112\sGB/);
	});

	it('writes minutes under an hour and a half, hours above, never zero', () => {
		expect(durationText(1080, 'en')).toMatch(/^18\s?m/);
		expect(durationText(5, 'en')).toMatch(/^1\s?m/);
		expect(durationText(7500, 'en')).toMatch(/^2\s?h\s5\s?m/);
		expect(durationText(7200, 'fr')).toMatch(/^2\s?h$/);
	});

	it('counts the part copied by bytes, by files when the size is unknown', () => {
		expect(percentDone(move({ doneBytes: 25, totalBytes: 100 }))).toBe(25);
		expect(percentDone(move({ totalBytes: 0, doneObjects: 1, totalObjects: 4 }))).toBe(25);
		expect(percentDone(move({ totalBytes: 0, totalObjects: 0 }))).toBe(0);
	});
});

describe('buttons and views', () => {
	it('offers pause while copying, resume when paused, retry after a failure', () => {
		expect(controlsOf(move({ state: 'copying' }))).toMatchObject({
			pause: true,
			resume: false
		});
		expect(controlsOf(move({ state: 'paused' }))).toMatchObject({ pause: false, resume: true });
		expect(controlsOf(move({ state: 'failed' }))).toMatchObject({ retry: true, cancel: true });
		expect(controlsOf(move({ state: 'freezing' }))).toMatchObject({
			pause: false,
			cancel: false
		});
	});

	it('picks the screen of a move', () => {
		expect(viewOf(null, null)).toBe('card');
		expect(viewOf(move({ state: 'copying' }), null)).toBe('progress');
		expect(viewOf(move({ state: 'awaiting_approval' }), null)).toBe('problems');
		expect(viewOf(move({ state: 'failed' }), null)).toBe('result');
		expect(viewOf(move({ state: 'switched' }), old())).toBe('old');
		expect(viewOf(move({ state: 'old_deleted' }), null)).toBe('card');
		expect(viewOf(move({ state: 'cancelled' }), null)).toBe('card');
	});
});

describe('targets', () => {
	it('offers "Another S3" only when Orrby already uses S3', () => {
		expect(targetsFor('local').map((t) => t.label)).toEqual(['S3']);
		expect(targetsFor('s3').map((t) => t.label)).toEqual(['Local storage', 'Another S3']);
	});

	it('needs a folder in the bucket', () => {
		expect(prefixMissing('')).toBe(true);
		expect(prefixMissing(' / ')).toBe(true);
		expect(prefixMissing(undefined)).toBe(true);
		expect(prefixMissing('orrby/')).toBe(false);
	});

	it('sends the keys with the target, trimmed, and nothing for the local disk', () => {
		const values = {
			...emptyS3(),
			endpoint: ' https://s3.example.org ',
			bucket: ' orrby-files ',
			accessKey: ' A ',
			secretKey: ' secret '
		};
		const body = targetOf('s3', values);
		expect(body.target.s3).toMatchObject({
			endpoint: 'https://s3.example.org',
			bucket: 'orrby-files',
			accessKey: 'A',
			secretKey: ' secret ',
			prefix: 'orrby/'
		});
		expect(targetOf('local', values)).toEqual({ target: { backend: 'local' } });
	});

	it('says where a storage is, never a key', () => {
		expect(whereText({ backend: 'local' })).toBe('Local storage');
		expect(whereText(S3)).toBe('S3 (orrby-files)');
	});
});

describe('history cap', () => {
	const target = targetOf('local', emptyS3());
	it('sends what was ticked only when the window asked for it', () => {
		const cap = check({ historyCap: { from: 5, to: 50, prunedBytes: 0 } });
		expect(startBody(target, cap, true).acceptHistoryCap).toBe(true);
		expect(startBody(target, cap, false).acceptHistoryCap).toBe(false);
		// Nothing was asked: a box ticked elsewhere does not accept anything.
		expect(startBody(target, check(), true).acceptHistoryCap).toBe(false);
	});
});

describe('refusals and errors', () => {
	it('tells to repair the current storage, not to erase the old one, when it does not answer', () => {
		expect(refusalText('old_storage_kept', { state: 'ready' })).toMatch(
			/Erase it or forget it/
		);
		const text = refusalText('old_storage_kept', { state: 'vault_locked' });
		expect(text).toMatch(/Repair the current storage first/);
		expect(text).toMatch(/do not erase the old one/);
	});

	it('reads the refusal of a refused move', () => {
		const error = new ApiError(422, 'move_refused', 'refused', {
			details: { refusal: 'target_not_empty' }
		});
		expect(errorText(error)).toMatch(/empty folder/);
		const prefix = new ApiError(422, 'validation', 'invalid', {
			fields: { 'target.s3.prefix': 'required' }
		});
		expect(errorText(prefix)).toMatch(/orrby\//);
		expect(errorText(new ApiError(409, 'move_bad_state', 'x'))).toMatch(
			/no longer in that state/
		);
		expect(errorText(new Error('boom'))).toMatch(/Something went wrong/);
	});

	it('says in words that the encryption of the files is running (409 files_crypt_running)', () => {
		const error = new ApiError(
			409,
			'files_crypt_running',
			'The encryption of the files cannot do this now: files_crypt_running.'
		);
		const text = errorText(error);
		expect(text).toMatch(/being encrypted or decrypted/);
		expect(text).not.toMatch(/files_crypt_running/);
	});
});

describe('banner text', () => {
	it('says the copy in the home page, or the old storage kept for a month', () => {
		expect(moveBannerText(move(), null, 'en')).toMatch(/31\sGB \/ 112\sGB/);
		expect(moveBannerText(move(), null, 'en')).toMatch(/in progress/);
		expect(moveBannerText(move({ state: 'paused', reason: 'admin' }), null, 'en')).toMatch(
			/^Storage change paused: 31\sGB \/ 112\sGB\.$/
		);
		expect(m.move_banner_paused({ done: '1', total: '2' }, { locale: 'fr' })).toBe(
			'Changement de stockage en pause\u00a0: 1 / 2.'
		);
		expect(moveBannerText(null, old({ remind: true }), 'en')).toMatch(/30 days/);
		expect(moveBannerText(null, old(), 'en')).toBeNull();
		expect(moveBannerText(move({ state: 'failed' }), null, 'en')).toBeNull();
		expect(moveBannerText(move({ state: 'switched' }), null, 'en')).toBeNull();
	});
});

describe('the texts seen on the captures (1.10.0)', () => {
	it('words a failure with the reason in lower case and a single period', () => {
		const text = failedText(
			move({ state: 'failed', reason: 'target_refused', reasonName: 'clip.mov' }),
			'en'
		);
		expect(text).not.toMatch(/\.\./);
		expect(text).toMatch(/failed: [a-z]/);
		expect(text).toContain('clip.mov. Orrby');
	});
	it('separates the thousands of the erase counter', () => {
		expect(eraseProgressText(14700, 48213, 'fr')).toMatch(/^14\s700 \/ 48\s213 /);
		expect(eraseProgressText(14700, 48213, 'en')).toMatch(/^14,700 \/ 48,213 /);
	});
	it('separates the thousands in the erase dialog, and names the old storage', () => {
		expect(eraseConfirmText('Local storage', 48213, 'fr')).toMatch(/ 48\s213 /);
		expect(eraseConfirmText('Local storage', 48213, 'en')).toMatch(
			/the old storage \(Local storage\) the 48,213 files/
		);
	});
	it('separates the thousands in the forget dialog, and names the old storage', () => {
		// The messages follow the locale of the test (en); the number follows the one given.
		const fr = forgetConfirmText('Stockage local', 48213, 'fr');
		expect(fr).toContain('(Stockage local)');
		expect(fr).toMatch(/ 48\s213 /);
		expect(forgetConfirmText('Local storage', 48213, 'en')).toMatch(
			/^Orrby forgets the old storage \(Local storage\) without erasing anything there\. The 48,213 files /
		);
	});
	it('puts a no-break space before the unit in French', () => {
		expect(durationText(1080, 'fr')).toBe('18\u00a0min');
		expect(durationText(7500, 'fr')).toBe('2\u00a0h 5\u00a0min');
	});
	it('words source_refused, a reason of the engine', () => {
		expect(reasonText(move({ state: 'failed', reason: 'source_refused' }))).not.toBe('');
	});
});

describe('the refusal of the erase when the old storage is the current one', () => {
	it('has its own words, not the generic message', () => {
		const text = errorText(new ApiError(409, 'old_is_current', 'x'));
		expect(text).toMatch(/old storage is the one Orrby uses/);
		expect(text).not.toMatch(/Something went wrong/);
	});
});

describe('every state of a move', () => {
	// A new state added to the type breaks this table at compile time.
	const ALL: Record<StorageMoveState, true> = {
		copying: true,
		paused: true,
		catching_up: true,
		freezing: true,
		awaiting_approval: true,
		failed: true,
		cancelling: true,
		cancelled: true,
		switched: true,
		old_deleting: true,
		old_deleted: true,
		old_forgotten: true
	};
	const everyState = Object.keys(ALL) as StorageMoveState[];

	it.each(everyState)('%s has its own text, or is never shown by the progress view', (state) => {
		const view = viewOf(move({ state }), null);
		// The progress view prints stateText: a state without a text would read "Copying".
		const ownText = state === 'copying' || stateText(state) !== stateText('copying');
		// The other views (card, problems, result) do not print the state.
		const shownElsewhere = ['card', 'problems', 'result'].includes(view);
		expect(view === 'progress' ? ownText : shownElsewhere).toBe(true);
	});

	it('never shows a state after the switch in the progress view', () => {
		for (const state of [
			'cancelled',
			'switched',
			'old_deleting',
			'old_deleted',
			'old_forgotten'
		] as const) {
			expect(viewOf(move({ state }), null)).not.toBe('progress');
			expect(viewOf(move({ state }), old())).not.toBe('progress');
		}
	});
});

describe('the words of the checks after a move', () => {
	it('says what an old storage in use means, and the way out', () => {
		const text = oldReasonText(move({ state: 'switched', reason: 'old_in_use' }));
		expect(text).toMatch(/Orrby stops erasing the old storage/);
		expect(text).toMatch(/something may have written to it after the switch/);
		expect(text).toMatch(/the marker Orrby left there at the switch is gone/);
		expect(text).toMatch(/another Orrby installation, or another application/);
		expect(text).toMatch(/Forget the old storage/);
	});

	it('says a file is missing without a gap when its name is not known (#125)', () => {
		const named = oldReasonText(
			move({ state: 'switched', reason: 'current_incomplete', reasonName: 'a.pdf' })
		);
		expect(named).toContain('a.pdf');
		for (const reasonName of [undefined, '']) {
			const text = oldReasonText(
				move({ state: 'switched', reason: 'current_incomplete', reasonName })
			);
			expect(text).toBe(m.move_reason_current_incomplete_unnamed());
			expect(text).not.toMatch(/\s{2}|\{|\bThe file is\b/);
		}
		// In French too: no "Le fichier  manque".
		const fr = m.move_reason_current_incomplete_unnamed({}, { locale: 'fr' });
		expect(fr).not.toMatch(/\s{2}/);
		expect(fr).toMatch(/^Un fichier manque/);
	});

	it('says what the problems of the switch really are, and the margin', () => {
		const text = m.move_problems_text({ count: 3 });
		expect(text).toMatch(/missing from the old storage stay missing/);
		expect(text).toMatch(/copied as they are/);
		expect(text).toMatch(/Up to 10 more problems/);
	});
});
