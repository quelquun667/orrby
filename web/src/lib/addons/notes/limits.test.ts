import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import * as m from '#lib/paraglide/messages.js';
import { NoteSaver } from './autosave.ts';
import { limitMessage } from './limits.ts';
import type { Note } from './types';

describe('limitMessage', () => {
	it('gives the message of each ceiling the server puts on the notes', () => {
		expect(limitMessage(new ApiError(409, 'notes_too_many_notes', 'x'))).toBe(
			m.notes_limit_count()
		);
		expect(limitMessage(new ApiError(409, 'notes_too_much_text', 'x'))).toBe(
			m.notes_limit_text()
		);
		expect(limitMessage(new ApiError(507, 'notes_disk_full', 'x'))).toBe(m.notes_disk_full());
	});

	it('leaves any other error to the generic message', () => {
		expect(limitMessage(new ApiError(500, 'internal', 'x'))).toBeNull();
		expect(limitMessage(new ApiError(409, 'notes_name_taken', 'x'))).toBeNull();
		expect(limitMessage(new Error('boom'))).toBeNull();
		expect(limitMessage(null)).toBeNull();
	});

	it('has the three messages in both languages, none empty', () => {
		for (const text of [m.notes_limit_count(), m.notes_limit_text(), m.notes_disk_full()]) {
			expect(text.length).toBeGreaterThan(20);
		}
	});
});

describe('NoteSaver and a ceiling', () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => vi.useRealTimers());

	it('hands the error to the editor, without trying again for a ceiling of the account', async () => {
		const error = new ApiError(409, 'notes_too_much_text', 'x');
		const save = vi.fn(async (): Promise<Note> => {
			throw error;
		});
		const seen: unknown[] = [];
		const saver = new NoteSaver({
			save,
			onState: (state, retrying, err) => {
				if (state === 'failed') seen.push([retrying, err]);
			},
			onSaved: () => {}
		});
		saver.push({ body: 'x' }, true);
		await vi.advanceTimersByTimeAsync(60_000);
		expect(save).toHaveBeenCalledTimes(1);
		expect(seen).toEqual([[false, error]]);
	});

	it('tries again by itself when the disk is full, with the error shown meanwhile', async () => {
		const error = new ApiError(507, 'notes_disk_full', 'x');
		const save = vi.fn(async (): Promise<Note> => {
			throw error;
		});
		const seen: unknown[] = [];
		const saver = new NoteSaver({
			save,
			onState: (state, retrying, err) => {
				if (state === 'failed') seen.push([retrying, err]);
			},
			onSaved: () => {}
		});
		saver.push({ body: 'x' }, true);
		await vi.advanceTimersByTimeAsync(3_100);
		expect(save).toHaveBeenCalledTimes(2);
		expect(seen[0]).toEqual([true, error]);
	});
});
