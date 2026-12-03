/** How much of a text file the viewer reads: 1 MiB, asked for with a Range header. */
export const MAX_TEXT_BYTES = 1024 * 1024;

/** An SVG is shown as an image, so it must be read whole: it gets more room. */
export const MAX_SVG_BYTES = 5 * 1024 * 1024;

export interface LimitedText {
	text: string;
	/** True when the file is longer than what was read. */
	truncated: boolean;
}

/** The Range header for the first `max` bytes. */
export function rangeHeader(max: number): string {
	return `bytes=0-${max - 1}`;
}

/**
 * Reads at most `max` bytes of a response as UTF-8 and stops there, whether
 * the server honoured the Range (206) or sent everything (200). `total` is
 * the size of the file when known, which tells a truncation even when the
 * body stops exactly at the limit. A multi-byte character cut by the limit
 * is dropped, never shown as a broken one.
 */
export async function readLimited(
	response: Response,
	max: number,
	total?: number
): Promise<LimitedText> {
	const reader = response.body?.getReader();
	if (!reader) {
		const bytes = new Uint8Array(await response.arrayBuffer());
		return finish(bytes.subarray(0, max), bytes.length > max || (total ?? 0) > max);
	}
	const chunks: Uint8Array[] = [];
	let length = 0;
	let more = false;
	for (;;) {
		const { done, value } = await reader.read();
		if (done) break;
		if (length + value.length > max) {
			chunks.push(value.subarray(0, max - length));
			length = max;
			more = true;
			await reader.cancel();
			break;
		}
		chunks.push(value);
		length += value.length;
	}
	const bytes = new Uint8Array(length);
	let at = 0;
	for (const chunk of chunks) {
		bytes.set(chunk, at);
		at += chunk.length;
	}
	return finish(bytes, more || (total ?? 0) > max);
}

function finish(bytes: Uint8Array, truncated: boolean): LimitedText {
	// Not `fatal`: a file that is not UTF-8 shows replacement characters. With
	// `stream` the incomplete character at a cut is held back, not decoded.
	const text = new TextDecoder('utf-8').decode(bytes, { stream: truncated });
	return { text, truncated };
}
