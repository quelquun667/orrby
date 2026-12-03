import { createCalendarApi } from './client.ts';
import type { CalendarApi } from './types';

/**
 * The Calendar API the screens use. Only the Calendar chunk imports this file.
 * `npm run dev:mock` has no Calendar: its screens need the Go server.
 */
export const calendarApi: CalendarApi = createCalendarApi();
