//go:build !solaris

package codexlive

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	log "github.com/sirupsen/logrus"
)

type dataChannelMessage struct {
	data     []byte
	isString bool
}

type dataChannelPipe struct {
	name        string
	done        <-chan struct{}
	queue       chan dataChannelMessage
	ready       chan struct{}
	readyOnce   sync.Once
	writable    chan struct{}
	destination *webrtc.DataChannel
	mu          sync.RWMutex
	onError     func(error)
}

type dataChannelBridge struct {
	done         <-chan struct{}
	downToUp     *dataChannelPipe
	upToDown     *dataChannelPipe
	closeOnce    sync.Once
	downstreamMu sync.Mutex
	downstream   *webrtc.DataChannel
	upstreamMu   sync.Mutex
	upstream     *webrtc.DataChannel
	inspector    atomic.Value // holds eventInspector
}

func newDataChannelPipe(name string, done <-chan struct{}, onError func(error)) *dataChannelPipe {
	pipe := &dataChannelPipe{
		name:     name,
		done:     done,
		queue:    make(chan dataChannelMessage, mediaDataQueueSize),
		ready:    make(chan struct{}),
		writable: make(chan struct{}, 1),
		onError:  onError,
	}
	go pipe.run()
	return pipe
}

func newDataChannelBridge(done <-chan struct{}, onError func(error)) *dataChannelBridge {
	return &dataChannelBridge{
		done:     done,
		downToUp: newDataChannelPipe("downToUp", done, onError),
		upToDown: newDataChannelPipe("upToDown", done, onError),
	}
}

func (b *dataChannelBridge) setInspector(inspector eventInspector) {
	if b == nil || inspector == nil {
		return
	}
	b.inspector.Store(inspector)
}

func (b *dataChannelBridge) inspectMessage(direction string, msg webrtc.DataChannelMessage) {
	if b == nil {
		return
	}
	if fn, ok := b.inspector.Load().(eventInspector); ok && fn != nil {
		fn(direction, msg.IsString, msg.Data)
	}
}

func relayRTP(name string, source *webrtc.TrackRemote, destination *webrtc.TrackLocalStaticRTP, done <-chan struct{}) {
	for {
		packet, _, errRead := source.ReadRTP()
		if errRead != nil {
			if !isClosedMediaError(errRead, done) {
				log.WithError(errRead).Debugf("codex live media: %s RTP read stopped", name)
			}
			return
		}
		normalizeRTPPacket(packet)
		if errWrite := destination.WriteRTP(packet); errWrite != nil {
			if !isClosedMediaError(errWrite, done) {
				log.WithError(errWrite).Debugf("codex live media: %s RTP write stopped", name)
			}
			return
		}
	}
}

func normalizeRTPPacket(packet *rtp.Packet) {
	if packet == nil {
		return
	}
	packet.Extension = false
	packet.ExtensionProfile = 0
	packet.Extensions = nil
}

func drainRTCP(name string, sender *webrtc.RTPSender, done <-chan struct{}) {
	if sender == nil {
		return
	}
	buf := make([]byte, 1500)
	for {
		if _, _, errRead := sender.Read(buf); errRead != nil {
			if !isClosedMediaError(errRead, done) {
				log.WithError(errRead).Debugf("codex live media: %s RTCP drain stopped", name)
			}
			return
		}
	}
}

func isClosedMediaError(err error, done <-chan struct{}) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func (b *dataChannelBridge) attachDownstream(channel *webrtc.DataChannel) {
	b.downstreamMu.Lock()
	if b.downstream != nil {
		b.downstreamMu.Unlock()
		if errClose := channel.Close(); errClose != nil {
			log.WithError(errClose).Debug("codex live media: close duplicate downstream DataChannel")
		}
		return
	}
	b.downstream = channel
	b.downstreamMu.Unlock()
	b.upToDown.setDestination(channel)
	b.bindSource(channel, b.downToUp)
}

func (b *dataChannelBridge) attachUpstream(channel *webrtc.DataChannel) {
	b.upstreamMu.Lock()
	if b.upstream != nil {
		b.upstreamMu.Unlock()
		if errClose := channel.Close(); errClose != nil {
			log.WithError(errClose).Debug("codex live media: close duplicate upstream DataChannel")
		}
		return
	}
	b.upstream = channel
	b.upstreamMu.Unlock()
	b.downToUp.setDestination(channel)
	b.bindSource(channel, b.upToDown)
}

func (b *dataChannelBridge) bindSource(channel *webrtc.DataChannel, destination *dataChannelPipe) {
	channel.OnMessage(func(message webrtc.DataChannelMessage) {
		if len(message.Data) > mediaDataMessageMaxSize {
			destination.reportError(fmt.Errorf("%s DataChannel message exceeds %d bytes", destination.name, mediaDataMessageMaxSize))
			return
		}
		b.inspectMessage(destination.name, message)
		payload := append([]byte(nil), message.Data...)
		select {
		case destination.queue <- dataChannelMessage{data: payload, isString: message.IsString}:
		case <-b.done:
		}
	})
	channel.OnError(func(err error) {
		destination.reportError(fmt.Errorf("%s DataChannel error: %w", destination.name, err))
	})
	channel.OnClose(func() {
		select {
		case <-b.done:
			return
		default:
			destination.reportError(fmt.Errorf("%s DataChannel closed", destination.name))
		}
	})
}

func (b *dataChannelBridge) close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		b.downstreamMu.Lock()
		downstream := b.downstream
		b.downstreamMu.Unlock()
		if downstream != nil {
			if errClose := downstream.Close(); errClose != nil {
				log.WithError(errClose).Debug("codex live media: close downstream DataChannel")
			}
		}
		b.upstreamMu.Lock()
		upstream := b.upstream
		b.upstreamMu.Unlock()
		if upstream != nil {
			if errClose := upstream.Close(); errClose != nil {
				log.WithError(errClose).Debug("codex live media: close upstream DataChannel")
			}
		}
	})
}

func (p *dataChannelPipe) setDestination(channel *webrtc.DataChannel) {
	p.mu.Lock()
	p.destination = channel
	p.mu.Unlock()
	markReady := func() {
		p.readyOnce.Do(func() { close(p.ready) })
	}
	channel.SetBufferedAmountLowThreshold(mediaDataBufferedMaxSize / 2)
	channel.OnBufferedAmountLow(func() {
		select {
		case p.writable <- struct{}{}:
		default:
		}
	})
	channel.OnOpen(markReady)
	if channel.ReadyState() == webrtc.DataChannelStateOpen {
		markReady()
	}
}

func (p *dataChannelPipe) run() {
	select {
	case <-p.ready:
	case <-p.done:
		return
	}
	for {
		select {
		case message := <-p.queue:
			p.mu.RLock()
			destination := p.destination
			p.mu.RUnlock()
			if destination == nil {
				p.reportError(fmt.Errorf("%s DataChannel destination unavailable", p.name))
				return
			}
			if !p.waitWritable(destination, len(message.data)) {
				return
			}
			var errSend error
			if message.isString {
				errSend = destination.SendText(string(message.data))
			} else {
				errSend = destination.Send(message.data)
			}
			if errSend != nil {
				p.reportError(fmt.Errorf("send %s DataChannel message: %w", p.name, errSend))
				return
			}
		case <-p.done:
			return
		}
	}
}

func (p *dataChannelPipe) waitWritable(destination *webrtc.DataChannel, messageSize int) bool {
	for destination.BufferedAmount()+uint64(messageSize) > mediaDataBufferedMaxSize {
		select {
		case <-p.writable:
		case <-p.done:
			return false
		}
	}
	return true
}

func (p *dataChannelPipe) reportError(err error) {
	if p.onError != nil {
		p.onError(err)
	}
}
