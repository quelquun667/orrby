import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from '#lib/api/client.ts';
import { NoteSaver, type SaveState } from './autosave.ts';
import type { Note, NoteInput } from './types';

const note = (over: Partial<Note> = {}): Note => ({
	id: '1',
	title: '',
	body: '',
	notebookId: null,
	tagIds: [],
	pinned: false,
	created: '2026-11-01T09:00:00.000Z',
	updated: '2026-11-01T09:00:00.000Z',
	...over
});

function setup(save: (patch: NoteInput) => Promise<Note>) {
	const states: string[] = [];
	const saved: Note[] = [];
	const saver = new NoteSaver({
		save,
		onState: (state: SaveState, retrying) => states.push(retrying ? `${state}+retry` : state),
		onSaved: (n) => saved.push(n)
	});
	return { saver, states, saved };
}

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

describe('NoteSaver', () => {
	it('waits for the last keystroke and sends everything typed in one request', async () => {
		const save = vi.fn(async () => note());
		const { saver, states } = setup(save);
		saver.push({ body: 'a' });
		await vi.advanceTimersByTimeAsync(500);
		saver.push({ body: 'ab', title: 'T' });
		await vi.advanceTimersByTimeAsync(799);
		expect(save).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(1);
		expect(save).toHaveBeenCalledOnce();
		expect(save).toHaveBeenCalledWith({ body: 'ab', title: 'T' });
		expect(states.at(-1)).toBe('saved');
		expect(saver.pending).toBe(false);
	});

	it('sends a pin or a notebook at once', async () => {
		const save = vi.fn(async () => note());
		const { saver } = setup(save);
		saver.push({ pinned: true }, true);
		await vi.advanceTimersByTimeAsync(0);
		expect(save).toHaveBeenCalledWith({ pinned: true });
	});

	it('keeps what is typed during a request for the next one', async () => {
		let release!: () => void;
		const save = vi.fn(
			(patch: NoteInput) =>
				new Promise<Note>((resolve) => {
					release = () => resolve(note({ body: patch.body }));
				})
		);
		const { saver, states } = setup(save);
		saver.push({ body: 'one' });
		await vi.advanceTimersByTimeAsync(800);
		saver.push({ body: 'one two' });
		release();
		await vi.advanceTimersByTimeAsync(800);
		expect(save).toHaveBeenCalledTimes(2);
		expect(save).toHaveBeenLastCalledWith({ body: 'one two' });
		release();
		await vi.advanceTimersByTimeAsync(0);
		expect(states.at(-1)).toBe('saved');
	});

	it('tries again by itself after a network failure, with growing waits, and keeps the text', async () => {
		const save = vi
			.fn<(patch: NoteInput) => Promise<Note>>()
			.mockRejectedValueOnce(new ApiError(0, 'network', 'offline'))
			.mockRejectedValueOnce(new ApiError(503, 'busy', 'busy'))
			.mockResolvedValue(note());
		const { saver, states, saved } = setup(save);
		saver.push({ body: 'text' });
		await vi.advanceTimersByTimeAsync(800);
		expect(states.at(-1)).toBe('failed+retry');
		await vi.advanceTimersByTimeAsync(2999);
		expect(save).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(1);
		expect(save).toHaveBeenCalledTimes(2);
		await vi.advanceTimersByTimeAsync(5999);
		expect(save).toHaveBeenCalledTimes(2);
		await vi.advanceTimersByTimeAsync(1);
		expect(save).toHaveBeenCalledTimes(3);
		expect(save).toHaveBeenLastCalledWith({ body: 'text' });
		expect(states.at(-1)).toBe('saved');
		expect(saved).toHaveLength(1);
	});

	it('does not retry what the server refused, but "Try now" does', async () => {
		const save = vi
			.fn<(patch: NoteInput) => Promise<Note>>()
			.mockRejectedValueOnce(new ApiError(413, 'notes_body_too_large', 'too big'))
			.mockResolvedValue(note());
		const { saver, states } = setup(save);
		saver.push({ body: 'huge' });
		await vi.advanceTimersByTimeAsync(800);
		expect(states.at(-1)).toBe('failed');
		await vi.advanceTimersByTimeAsync(120_000);
		expect(save).toHaveBeenCalledTimes(1);
		await saver.flush();
		expect(save).toHaveBeenCalledTimes(2);
		expect(states.at(-1)).toBe('saved');
	});

	it('sends what is waiting when the person leaves, and nothing after a discard', async () => {
		const save = vi.fn(async () => note());
		const left = setup(save);
		left.saver.push({ body: 'unsent' });
		left.saver.dispose();
		await vi.advanceTimersByTimeAsync(0);
		expect(save).toHaveBeenCalledWith({ body: 'unsent' });

		const gone = vi.fn(async () => note());
		const deleted = setup(gone);
		deleted.saver.push({ body: 'x' });
		deleted.saver.discard();
		await vi.advanceTimersByTimeAsync(5000);
		expect(gone).not.toHaveBeenCalled();
	});
});
