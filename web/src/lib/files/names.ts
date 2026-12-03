import type { FieldCode } from '#lib/api/types.ts';

/** The longest name, in UTF-8 bytes (internal/files/names.go). */
export const NAME_MAX_BYTES = 255;

const encoder = new TextEncoder();

const formatChar = /^\p{Cf}$/u;

/**
 * An invisible format character (Unicode Cf) that can fake a name: bidi
 * controls such as U+202E, zero-width characters. The joiners U+200C and
 * U+200D are allowed: emoji and scripts such as Persian need them
 * (isHiddenFormat in internal/files/names.go).
 */
function isHiddenFormat(char: string): boolean {
	return char !== '\u200c' && char !== '\u200d' && formatChar.test(char);
}

/** "/", Go's unicode.IsControl (C0 controls, DEL and C1 controls) and hidden format characters. */
function isForbiddenChar(char: string): boolean {
	const code = char.codePointAt(0) ?? 0;
	return char === '/' || code <= 0x1f || (code >= 0x7f && code <= 0x9f) || isHiddenFormat(char);
}

/**
 * The first rule a file or folder name breaks, or null when it is
 * acceptable; the server applies the same rules in the same order
 * (internal/files/names.go): required, too_long, invalid. A name is refused
 * when it is "." or "..", holds "/", a control character or a hidden format
 * character (which lets a name fake its extension), or starts or ends with a
 * space. Trim what people type before checking it.
 */
export function validateName(name: string): FieldCode | null {
	if (name === '') return 'required';
	if (encoder.encode(name).length > NAME_MAX_BYTES) return 'too_long';
	if (name === '.' || name === '..' || name.trim() !== name) return 'invalid';
	// Lone surrogates are not valid UTF-8.
	if (!name.isWellFormed() || [...name].some(isForbiddenChar)) return 'invalid';
	return null;
}
