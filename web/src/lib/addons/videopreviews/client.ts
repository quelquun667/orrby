/*
 * The Video previews addon has no screen of its own: its posters are
 * ordinary thumbnails (GET /nodes/{id}/thumbnail), and the details panel
 * asks it for the duration of a video:
 *
 *   GET /api/v1/addons/videopreviews/media/{id}
 *     200 { state: 'none' | 'pending' | 'ready' | 'failed', durationSeconds: number | null }
 *     404 for a file the person may not view, or when the addon is not added.
 */
import { API_BASE, reportAddonNotFound } from '#lib/api/client.ts';

/** What the addon knows of a video. */
export interface VideoMedia {
	state: 'none' | 'pending' | 'ready' | 'failed';
	/** Seconds; null when unknown or not probed yet. */
	durationSeconds: number | null;
}

/** Where the addon's routes live. */
export const VIDEO_PREVIEWS_BASE = `${API_BASE}/addons/videopreviews`;

/**
 * The media of a video, or null when the addon does not answer (not added,
 * removed meanwhile, a file the person may not view, offline): the panel
 * then shows no duration, and nothing else changes.
 */
export async function videoMedia(
	id: string,
	fetchFn: typeof fetch = (input, init) => fetch(input, init)
): Promise<VideoMedia | null> {
	try {
		const address = `${VIDEO_PREVIEWS_BASE}/media/${encodeURIComponent(id)}`;
		const response = await fetchFn(address, {
			credentials: 'same-origin',
			headers: { Accept: 'application/json' }
		});
		if (!response.ok) {
			// 404 is also a file the person may not view: only the code says the component left.
			if (response.status === 404) {
				const body = (await response.json().catch(() => null)) as {
					error?: { code?: string };
				} | null;
				reportAddonNotFound(404, body?.error?.code ?? '', address);
			}
			return null;
		}
		const body = (await response.json()) as Partial<VideoMedia>;
		const seconds = body.durationSeconds;
		return {
			state: body.state ?? 'none',
			durationSeconds:
				typeof seconds === 'number' && Number.isFinite(seconds) && seconds >= 0
					? seconds
					: null
		};
	} catch {
		return null;
	}
}

/** A duration as a player shows it: 0:07, 4:05, 1:02:03. */
export function durationLabel(seconds: number): string {
	const total = Math.max(0, Math.round(seconds));
	const h = Math.floor(total / 3600);
	const m = Math.floor((total % 3600) / 60);
	const s = total % 60;
	const pad = (n: number) => String(n).padStart(2, '0');
	return h > 0 ? `${h}:${pad(m)}:${pad(s)}` : `${m}:${pad(s)}`;
}
