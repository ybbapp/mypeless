const localName = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.local$/i;

export function lanAddress(address) {
  if (/^(?:\d{1,3}\.){3}\d{1,3}$/.test(address)) {
    const octets = address.split('.').map(Number);
    const [first, second] = octets;
    return octets.every(value => value < 256) && (first === 10 || first === 127 ||
      first === 172 && second >= 16 && second <= 31 || first === 192 && second === 168 ||
      first === 169 && second === 254);
  }
  if (!/^[a-f0-9:.]+$/i.test(address) || !address.includes(':')) return false;
  try {
    const normalized = new URL(`http://[${address}]/`).hostname.slice(1, -1);
    if (normalized === '::1') return true;
    const first = Number.parseInt(normalized.split(':', 1)[0], 16);
    return (first & 0xfe00) === 0xfc00 || (first & 0xffc0) === 0xfe80;
  } catch {
    return false;
  }
}

export function allowCandidate(candidate, allowLocalName = false) {
  if (typeof candidate !== 'string' || !candidate.startsWith('candidate:')) return false;
  const [, component, protocol, , address, port, marker, kind] = candidate.split(/ +/);
  return component === '1' && protocol?.toLowerCase() === 'udp' && Number(port) > 0 && Number(port) <= 65535 &&
    marker === 'typ' && (kind === 'host' || kind === 'prflx') &&
    (lanAddress(address) || allowLocalName && kind === 'host' && localName.test(address));
}

export function lanSDP(sdp, allowLocalName = false) {
  return sdp.split(/\r?\n/).filter(line => !line.startsWith('a=remote-candidates:') &&
    (!line.startsWith('a=candidate:') || allowCandidate(line.slice(2), allowLocalName))).join('\r\n');
}
