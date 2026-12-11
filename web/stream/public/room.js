export const pairingCode = /^[a-f0-9]{32}$/;
export const signalProtocol = 'mypeless-lan-v1';

export async function roomFor(id) {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(id));
  return Array.from(new Uint8Array(digest, 0, 16), byte => byte.toString(16).padStart(2, '0')).join('');
}

