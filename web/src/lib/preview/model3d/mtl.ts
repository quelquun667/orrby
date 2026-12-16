/*
 * The colours of an OBJ (#56): the diffuse colour (`Kd`) of each material of
 * the `.mtl` file next to it, nothing else (no texture, no Ka, no Ks). A `.mtl`
 * that is missing, too big, unreadable or badly formed leaves the neutral colour:
 * no error is shown. The name comes from the `mtllib` line of the OBJ, and
 * only a file of the same folder is asked for.
 */

/** A colour, red, green and blue from 0 to 1. */
export type Rgb = [number, number, number];

/** The triangles (3 indices each) from `start`, `count` indices long, that use the material `name`. */
export interface MaterialRange {
	name: string;
	start: number;
	count: number;
}

/** A range with its colour, or null where the `.mtl` gives none. */
export interface Paint {
	start: number;
	count: number;
	rgb: Rgb | null;
}

/** More than this much of `.mtl` is not read: a few KiB is what a model has. */
export const MTL_MAX_BYTES = 1024 * 1024;

/** The longest wait for the `.mtl`: after it, the model shows in the neutral colour (a slow disk or bucket). */
export const MTL_MAX_WAIT_MS = 5000;

/** The line is read as Latin-1 (eachLine); the names of files and materials are UTF-8. */
export function utf8(latin1: string): string {
	const bytes = new Uint8Array(latin1.length);
	for (let i = 0; i < latin1.length; i++) bytes[i] = latin1.charCodeAt(i) & 0xff;
	return new TextDecoder().decode(bytes);
}

/** The text of a line after its keyword, blanks cut off at both ends; empty when there is none. */
export function afterKeyword(line: string, keyword: string): string | null {
	const match = new RegExp(`^[ \\t]*${keyword}[ \\t]+(.*?)[ \\t\\r]*$`).exec(line);
	return match ? utf8(match[1]) : null;
}

/**
 * The file a `mtllib` line names, if it is in the same folder: it ends in `.mtl`
 * (in any case, the server's rule), no `/`, no `\`, no `:` (a drive or a
 * scheme), no NUL, and not `.` or `..`. The line may name several files
 * (`mtllib a.mtl b.mtl`): the first one that passes is read. A name may hold
 * spaces (`my model.mtl`): a file ends at a `.mtl` followed by a blank.
 */
export function mtlName(name: string | null): string | null {
	if (name === null) return null;
	for (const match of name.matchAll(/\S.*?\.mtl(?=[ \t]|$)/gi)) {
		const file = match[0];
		if (!/[\\/:\0]/.test(file) && file !== '.' && file !== '..') return file;
	}
	return null;
}

/** The `Kd` of each `newmtl` of a `.mtl`; a line that is not well formed is skipped. */
export function parseMtl(text: string): Map<string, Rgb> {
	const colours = new Map<string, Rgb>();
	let name: string | null = null;
	for (const line of text.split('\n')) {
		const material = /^[ \t]*newmtl[ \t]+(.*?)[ \t\r]*$/.exec(line);
		if (material) {
			name = material[1];
			continue;
		}
		// `Kd r` alone means `Kd r r r` (the MTL format); two values are not a colour.
		const kd = /^[ \t]*Kd[ \t]+(\S+)(?:[ \t]+(\S+)[ \t]+(\S+))?[ \t\r]*$/.exec(line);
		if (!kd || name === null) continue;
		const values = kd[2] === undefined ? [kd[1], kd[1], kd[1]] : [kd[1], kd[2], kd[3]];
		const rgb = values.map(Number);
		const DECIMAL = /^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/;
		if (!values.every((v) => DECIMAL.test(v))) continue;
		if (rgb.some((v) => !Number.isFinite(v) || v < 0 || v > 1)) continue;
		colours.set(name, rgb as Rgb);
	}
	return colours;
}

/** What the materials of an OBJ look like with the colours of its `.mtl`. */
export function paintOf(ranges: MaterialRange[], colours: Map<string, Rgb>): Paint[] {
	return ranges.map((r) => ({
		start: r.start,
		count: r.count,
		rgb: colours.get(r.name) ?? null
	}));
}

/**
 * Reads the `.mtl` named by the OBJ through the same route as the files next to
 * a glTF (the person's own rights). Nothing is thrown: whatever goes wrong
 * gives no colour.
 */
export async function loadMtlColours(
	name: string | null,
	related: ((path: string) => string) | null,
	signal: AbortSignal
): Promise<Map<string, Rgb>> {
	const file = mtlName(name);
	if (file === null || related === null) return new Map();
	// Not waited for longer than MTL_MAX_WAIT_MS: the request is cancelled and the answer is
	// "no colour", even from a fetch that never settles.
	const limit = new AbortController();
	const stop = () => limit.abort();
	signal.addEventListener('abort', stop);
	let timer: ReturnType<typeof setTimeout> | undefined;
	const late = new Promise<Map<string, Rgb>>((resolve) => {
		timer = setTimeout(() => {
			limit.abort();
			resolve(new Map());
		}, MTL_MAX_WAIT_MS);
	});
	try {
		return await Promise.race([readMtl(related(file), limit.signal), late]);
	} finally {
		clearTimeout(timer);
		signal.removeEventListener('abort', stop);
	}
}

async function readMtl(url: string, signal: AbortSignal): Promise<Map<string, Rgb>> {
	try {
		const response = await fetch(url, { signal, credentials: 'same-origin' });
		if (!response.ok || !response.body) return new Map();
		const length = Number(response.headers.get('content-length'));
		if (length > MTL_MAX_BYTES) return new Map();
		const reader = response.body.getReader();
		const chunks: Uint8Array[] = [];
		let total = 0;
		for (;;) {
			const { done, value } = await reader.read();
			if (done) break;
			total += value.length;
			if (total > MTL_MAX_BYTES) {
				void reader.cancel();
				return new Map();
			}
			chunks.push(value);
		}
		const bytes = new Uint8Array(total);
		let at = 0;
		for (const chunk of chunks) {
			bytes.set(chunk, at);
			at += chunk.length;
		}
		return parseMtl(new TextDecoder().decode(bytes));
	} catch {
		return new Map();
	}
}
