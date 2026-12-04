/** Saves a blob the browser holds as a file with this name (the protected archive of POST /account/export). */
export function saveBlob(blob: Blob, filename: string): void {
	const url = URL.createObjectURL(blob);
	const link = document.createElement('a');
	link.href = url;
	link.download = filename;
	link.rel = 'noopener';
	document.body.append(link);
	link.click();
	link.remove();
	// The download has started once the click returned: the address can go.
	setTimeout(() => URL.revokeObjectURL(url), 60_000);
}
