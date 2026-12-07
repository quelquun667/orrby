/*
 * The Convert component's routes (internal/addons/convert/http.go):
 *
 *   GET  /api/v1/addons/convert/actions/{nodeId}
 *     200 { available, actions: [{ id, family, ext, resize, needsSize }] }
 *   POST /api/v1/addons/convert/convert { nodes, action, maxSide? }
 *     202 { tasks: [{ node, task }] }
 *
 * A refusal is `{ error: { code, message, node? } }`; `node` names the file
 * it is about. Only the dialog imports this file.
 */
import { API_BASE, reportAddonNotFound } from '#lib/api/client.ts';

export const CONVERT_BASE = `${API_BASE}/addons/convert`;

/** One conversion offered for a file. */
export interface ConvertOffer {
	/** "image.webp", "video.mp4", "audio.mp3". */
	id: string;
	family: 'image' | 'video' | 'audio';
	/** The extension of the result, with its dot (".webp"). */
	ext: string;
	/** The conversion takes a size (pictures). */
	resize: boolean;
	/** It keeps the file's format: it is offered only with a size. */
	needsSize: boolean;
}

/** A refusal of a route, or a failure to reach it. */
export class ConvertError extends Error {
	readonly status: number;
	readonly code: string;
	/** The file the refusal is about, when it is about one. */
	readonly node: string | undefined;

	constructor(status: number, code: string, message: string, node?: string) {
		super(message);
		this.name = 'ConvertError';
		this.status = status;
		this.code = code;
		this.node = node;
	}
}

async function request<T>(
	fetchFn: typeof fetch,
	method: string,
	path: string,
	body?: unknown
): Promise<T> {
	let response: Response;
	try {
		response = await fetchFn(`${CONVERT_BASE}${path}`, {
			method,
			credentials: 'same-origin',
			headers: {
				Accept: 'application/json',
				...(body === undefined ? {} : { 'Content-Type': 'application/json' })
			},
			body: body === undefined ? undefined : JSON.stringify(body)
		});
	} catch {
		throw new ConvertError(0, 'network', 'Could not reach the server');
	}
	if (!response.ok) {
		const parsed = (await response.json().catch(() => null)) as {
			error?: { code?: string; message?: string; node?: string };
		} | null;
		const error = parsed?.error;
		const code = typeof error?.code === 'string' ? error.code : 'unknown';
		reportAddonNotFound(response.status, code, `${CONVERT_BASE}${path}`);
		throw new ConvertError(
			response.status,
			code,
			error?.message ?? response.statusText,
			error?.node
		);
	}
	return (await response.json()) as T;
}

export interface ConvertApi {
	/** What can be done to a file; empty when nothing fits. */
	offers(nodeId: string): Promise<ConvertOffer[]>;
	/** Queues one task per file; returns the task ids by file. */
	convert(input: {
		nodes: string[];
		action: string;
		maxSide?: number;
	}): Promise<{ node: string; task: number }[]>;
}

export function createConvertApi(
	fetchFn: typeof fetch = (input, init) => fetch(input, init)
): ConvertApi {
	return {
		async offers(nodeId) {
			const answer = await request<{ available: boolean; actions: ConvertOffer[] }>(
				fetchFn,
				'GET',
				`/actions/${encodeURIComponent(nodeId)}`
			);
			return answer.available ? answer.actions : [];
		},
		async convert(input) {
			const answer = await request<{ tasks: { node: string; task: number }[] }>(
				fetchFn,
				'POST',
				'/convert',
				input
			);
			return answer.tasks;
		}
	};
}
