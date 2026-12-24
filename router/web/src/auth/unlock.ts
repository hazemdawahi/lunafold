// The device's own unlock, by the name its owner knows. In a file of its own: a button can say it without the passkey
// code, which loads when something asks for it.

/**
 * What this device calls its own unlock, for the buttons that ask for it ("Sign in with Face ID"). The page cannot see
 * which one a device really has (an iPhone with a home button has Touch ID): the device's own prompt says the right one.
 */
export function unlockName(ua: string = navigator.userAgent, touch: boolean = navigator.maxTouchPoints > 1): string {
  if (/iPhone/.test(ua)) return "Face ID";
  // An iPad asks for the page of a Mac: only its touch screen tells them apart.
  if (/iPad/.test(ua) || (/Macintosh/.test(ua) && touch)) return "Face ID or Touch ID";
  if (/Macintosh/.test(ua)) return "Touch ID";
  if (/Windows/.test(ua)) return "Windows Hello";
  if (/Android/.test(ua)) return "your fingerprint or face";
  return "your face, fingerprint or screen lock";
}
