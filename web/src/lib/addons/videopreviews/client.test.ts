import { describe, expect, it } from 'vitest';
import { durationLabel, videoMedia, VIDEO_PREVIEWS_BASE } from './client.ts';

describe('durationLabel', () => {
	it('writes minutes and seconds, and hours when there are some', () => {
		expect(durationLabel(0)).toBe('0:00');
		expect(durationLabel(7.4)).toBe('0:07');
		expect(durationLabel(245)).toBe('4:05');
		expect(durationLabel(3723)).toBe('1:02:03');
		expect(durationLabel(-3)).toBe('0:00');
	});
});

describe('videoMedia', () => {
	const answer = (status: number, body: unknown) =>
		(async () =>
			new Response(JSON.stringify(body), {
				status,
				headers: { 'Content-Type': 'application/json' }
			})) as typeof fetch;

	it('asks the addon for the media of a video', async () => {
		let url = '';
		const fetchFn = (async (input: RequestInfo | URL) => {
			url = String(input);
			return new Response(JSON.stringify({ state: 'ready', durationSeconds: 12.5 }));
		}) as typeof fetch;
		expect(await videoMedia('a b', fetchFn)).toEqual({ state: 'ready', durationSeconds: 12.5 });
		expect(url).toBe(`${VIDEO_PREVIEWS_BASE}/media/a%20b`);
	});

	it('gives null when the addon does not answer, and no duration that is not a number', async () => {
		expect(await videoMedia('x', answer(404, { error: { code: 'not_found' } }))).toBeNull();
		expect(
			await videoMedia('x', (async () => {
				throw new TypeError('offline');
			}) as typeof fetch)
		).toBeNull();
		expect(
			await videoMedia('x', answer(200, { state: 'pending', durationSeconds: 'NaN' }))
		).toEqual({ state: 'pending', durationSeconds: null });
	});
});
