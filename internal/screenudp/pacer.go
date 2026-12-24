package screenudp

import "time"

// Pacer spaces datagrams at a fixed interval so a frame does not burst-fill a Wi-Fi queue.
type Pacer struct {
	bytesPerSecond int64
	next           time.Time
}

func NewPacer(bytesPerSecond int64) *Pacer {
	if bytesPerSecond <= 0 {
		bytesPerSecond = 1
	}
	return &Pacer{bytesPerSecond: bytesPerSecond}
}

func (p *Pacer) Wait(packetBytes int) {
	if packetBytes <= 0 {
		return
	}
	now := time.Now()
	if p.next.After(now) {
		time.Sleep(p.next.Sub(now))
	}
	now = time.Now()
	d := time.Duration((int64(packetBytes) * int64(time.Second)) / p.bytesPerSecond)
	if p.next.Before(now) {
		p.next = now
	}
	p.next = p.next.Add(d)
}
