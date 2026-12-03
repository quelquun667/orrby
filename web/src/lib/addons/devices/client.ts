/*
 * The real client of the Devices API (types.ts): `fetch` against the Go
 * server, errors as ApiError like the core client, and the WebSocket.
 */
import { API_BASE, ApiError, parseError, query } from '#lib/api/client.ts';
import type { DevicesApi, DevicesServerMessage, Send } from './types';

/** Where the Devices routes live. */
export const DEVICES_BASE = `${API_BASE}/addons/devices`;

export function createDevicesApi(
	fetchFn: typeof fetch = (input, init) => fetch(input, init),
	base: string = DEVICES_BASE
): DevicesApi {
	async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
		let response: Response;
		try {
			response = await fetchFn(`${base}${path}`, {
				method,
				credentials: 'same-origin',
				headers: {
					Accept: 'application/json',
					...(body === undefined ? {} : { 'Content-Type': 'application/json' })
				},
				body: body === undefined ? undefined : JSON.stringify(body)
			});
		} catch {
			throw new ApiError(0, 'network', 'Could not reach the server');
		}
		if (!response.ok) throw await parseError(response);
		if (response.status === 204) return undefined as T;
		return (await response.json()) as T;
	}
	const id = (value: string) => encodeURIComponent(value);

	return {
		listDevices: () => request('GET', '/devices'),
		registerDevice: (body) => request('POST', '/devices', body),
		renameDevice: (d, name) => request('PATCH', `/devices/${id(d)}`, { name }),
		forgetDevice: (d) => request('DELETE', `/devices/${id(d)}`),
		connect(deviceId, onMessage, onClose) {
			const url = new URL(
				`${base}/ws${query({ device: deviceId })}`,
				globalThis.location.href
			);
			url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
			const socket = new WebSocket(url);
			let replaced = false;
			socket.addEventListener('message', (event) => {
				const message = JSON.parse(String(event.data)) as DevicesServerMessage;
				if (message.type === 'replaced') replaced = true;
				onMessage(message);
			});
			socket.addEventListener('close', () => onClose?.(!replaced));
			return { close: () => socket.close() };
		},
		listSends: (device) => request('GET', `/sends${query({ device })}`),
		createSend: (body) => request('POST', '/sends', body),
		uploadSend: (s, file, onProgress) =>
			new Promise<Send>((resolve, reject) => {
				// XMLHttpRequest: fetch has no upload progress.
				const xhr = new XMLHttpRequest();
				xhr.open('PUT', `${base}/sends/${id(s)}/content`);
				xhr.setRequestHeader('Accept', 'application/json');
				xhr.upload.addEventListener('progress', (e) => onProgress?.(e.loaded));
				xhr.addEventListener('load', () => {
					const response = new Response(xhr.responseText, { status: xhr.status });
					if (xhr.status >= 200 && xhr.status < 300)
						resolve(response.json() as Promise<Send>);
					else parseError(response).then(reject, reject);
				});
				xhr.addEventListener('error', () =>
					reject(new ApiError(0, 'network', 'Could not reach the server'))
				);
				xhr.send(file);
			}),
		sendPreviewUrl: (s) => `${base}/sends/${id(s)}/content`,
		sendDownloadUrl: (s) => `${base}/sends/${id(s)}/download`,
		saveSend: (s, body) => request('POST', `/sends/${id(s)}/save`, body),
		declineSend: (s) => request('POST', `/sends/${id(s)}/decline`),
		cancelSend: (s) => request('DELETE', `/sends/${id(s)}`)
	};
}
