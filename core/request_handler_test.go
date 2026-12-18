package core

import (
	"context"
	"testing"

	. "github.com/onsi/gomega"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"go.fd.io/govpp/adapter/mock"
	"go.fd.io/govpp/api"
	interfaces "go.fd.io/govpp/binapi/interface"
)

type decodeCountingCodec struct {
	MessageCodec
	decodes int
}

func (c *decodeCountingCodec) DecodeMsg(data []byte, msg api.Message) error {
	c.decodes++
	return c.MessageCodec.DecodeMsg(data, msg)
}

func TestLateReplyAfterStreamClose(t *testing.T) {
	g := NewWithT(t)
	vpp := mock.NewVppAdapter()
	conn, err := Connect(vpp)
	g.Expect(err).NotTo(HaveOccurred())
	t.Cleanup(conn.Disconnect)

	logger, hook := logtest.NewNullLogger()
	logger.SetLevel(logrus.WarnLevel)
	conn.logger = logger.WithField("connId", conn.connId)
	codec := &decodeCountingCodec{MessageCodec: conn.codec}
	conn.codec = codec

	stream, err := conn.NewStream(context.Background())
	g.Expect(err).NotTo(HaveOccurred())
	channelID := stream.(*Stream).channel.id
	g.Expect(stream.Close()).To(Succeed())

	reply := &ControlPingReply{Retval: 42}
	msgID, err := conn.GetMessageID(reply)
	g.Expect(err).NotTo(HaveOccurred())
	data, err := vpp.ReplyBytes(mock.MessageDTO{
		ClientID: packRequestContext(channelID, true, 1),
	}, reply)
	g.Expect(err).NotTo(HaveOccurred())

	conn.msgCallback(msgID, data)
	entries := hook.AllEntries()
	g.Expect(entries).To(HaveLen(1))
	g.Expect(entries[0].Level).To(Equal(logrus.WarnLevel))
	g.Expect(entries[0].Data).To(HaveKeyWithValue("chanId", channelID))
	g.Expect(entries[0].Data).To(HaveKeyWithValue("msgName", reply.GetMessageName()))
	g.Expect(codec.decodes).To(BeZero())

	logger.SetLevel(logrus.DebugLevel)
	hook.Reset()
	conn.msgCallback(msgID, data)
	entries = hook.AllEntries()
	g.Expect(entries).To(HaveLen(2))
	g.Expect(entries[0].Level).To(Equal(logrus.DebugLevel))
	g.Expect(entries[0].Message).To(ContainSubstring("Retval:42"))
	g.Expect(codec.decodes).To(Equal(1))
}

func TestNotificationMessageAfterUnsubscribe(t *testing.T) {
	ctx := setupTest(t)
	defer ctx.teardownTest()

	notifMsg := &interfaces.SwInterfaceEvent{}
	msgID, err := ctx.conn.GetMessageID(notifMsg)
	Expect(err).ShouldNot(HaveOccurred())

	// Before subscribing, isNotificationMessage should return false
	isNotif := ctx.conn.isNotificationMessage(msgID)
	Expect(isNotif).Should(BeFalse())

	// Subscribe to the notification
	notifChan := make(chan api.Message, 10)
	sub, err := ctx.ch.SubscribeNotification(notifChan, notifMsg)
	Expect(err).ShouldNot(HaveOccurred())
	Expect(sub).ShouldNot(BeNil())

	// After subscribing, isNotificationMessage should return true
	isNotif = ctx.conn.isNotificationMessage(msgID)
	Expect(isNotif).Should(BeTrue())

	// Unsubscribe from the notification
	err = sub.Unsubscribe()
	Expect(err).ShouldNot(HaveOccurred())

	// After unsubscribing the last (and only) subscription, isNotificationMessage should return false
	isNotif = ctx.conn.isNotificationMessage(msgID)
	Expect(isNotif).Should(BeFalse(), "isNotificationMessage should return false after unsubscribing from the last subscription")
}
