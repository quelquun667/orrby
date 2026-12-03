/**
 * `pdfjs-dist`, loaded only when a PDF is opened. Its worker is a file of the
 * build (Vite gives it its own hashed URL), so it comes from Orrby's own
 * binary: nothing is fetched from another address.
 */
export type PdfModule = typeof import('pdfjs-dist');

let loaded: Promise<PdfModule> | null = null;

export function loadPdf(): Promise<PdfModule> {
	loaded ??= (async () => {
		const [pdf, worker] = await Promise.all([
			import('pdfjs-dist'),
			import('pdfjs-dist/build/pdf.worker.min.mjs?url')
		]);
		pdf.GlobalWorkerOptions.workerSrc = worker.default;
		return pdf;
	})().catch((error: unknown) => {
		// A failed load (offline) can be tried again.
		loaded = null;
		throw error;
	});
	return loaded;
}

/** The zoom steps of the PDF reader, as a multiplier of the fitted width. */
export const PDF_MIN_ZOOM = 0.5;
export const PDF_MAX_ZOOM = 4;
export const PDF_STEP = 1.25;

export function clampPdfZoom(zoom: number): number {
	return Math.min(PDF_MAX_ZOOM, Math.max(PDF_MIN_ZOOM, zoom));
}

/** A page number kept inside the document; anything that is not a number stays where it is. */
export function clampPage(page: number, count: number, fallback: number): number {
	if (!Number.isFinite(page)) return fallback;
	return Math.min(Math.max(1, Math.trunc(page)), Math.max(1, count));
}

/**
 * What `getDocument` is given besides the link. Both are the defaults of
 * pdf.js, written out so that an update cannot turn them back on: no
 * `eval` or `new Function` to run a font program, and no XFA forms (the
 * XML-based ones, a larger surface than the viewer needs).
 */
export const PDF_DOCUMENT_OPTIONS = { isEvalSupported: false, enableXfa: false } as const;

export function pdfDocumentParams(url: string) {
	return { url, ...PDF_DOCUMENT_OPTIONS };
}

/** The most pixels a canvas of a page may have: 2^25, as `maxCanvasPixels` of the pdf.js viewer. */
export const PDF_MAX_CANVAS_PIXELS = 2 ** 25;

/**
 * The multiplier (at most 1) that brings a canvas of `width` x `height` pixels
 * under the limit, keeping its proportions. A page of extreme proportions or
 * size would otherwise ask the browser for a canvas it cannot give, and take
 * the tab down. A size that is not a positive number gives 1.
 */
export function canvasScale(
	width: number,
	height: number,
	max: number = PDF_MAX_CANVAS_PIXELS
): number {
	const pixels = width * height;
	if (!(pixels > max)) return 1;
	return Math.sqrt(max / pixels);
}
