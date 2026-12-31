// Cooperative guard for administrator SPA navigation and credential panels.
export const ENROLLMENT_LEAVE = "rlark:enrollment-leave";

export function canLeaveEnrollment(): boolean {
  return window.dispatchEvent(
    new Event(ENROLLMENT_LEAVE, { cancelable: true }),
  );
}
