import { MOCK_API } from '#lib/api/index.ts';
import { createDevicesApi } from './client.ts';
import { createMockDevicesApi } from './mock.ts';
import type { DevicesApi } from './types';

/**
 * The Devices API the screens use: the real one, or the in-memory one for
 * `npm run dev:mock`. Only the Devices chunk imports this file.
 */
export const devicesApi: DevicesApi = MOCK_API
	? createMockDevicesApi({ many: 18 })
	: createDevicesApi();
