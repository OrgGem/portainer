package webhook

import (
	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	dberrors "github.com/portainer/portainer/api/dataservices/errors"
)

type ServiceTx struct {
	dataservices.BaseDataServiceTx[p.Webhook, p.WebhookID]
}

func (s *Service) Tx(tx p.Transaction) ServiceTx {
	return ServiceTx{dataservices.BaseDataServiceTx[p.Webhook, p.WebhookID]{Bucket: BucketName, Connection: s.Connection, Tx: tx}}
}

func (s ServiceTx) Create(w *p.Webhook) error {
	return s.Tx.CreateObject(BucketName, func(id uint64) (int, any) { w.ID = p.WebhookID(id); return int(id), w })
}

func (s ServiceTx) find(match func(p.Webhook) bool) (*p.Webhook, error) {
	ws, err := s.ReadAll(match)
	if err != nil {
		return nil, err
	}
	if len(ws) == 0 {
		return nil, dberrors.ErrObjectNotFound
	}
	return &ws[0], nil
}

func (s ServiceTx) WebhookByToken(token string) (*p.Webhook, error) {
	return s.find(func(w p.Webhook) bool { return w.Token == token })
}
func (s ServiceTx) WebhookByResourceID(id string) (*p.Webhook, error) {
	return s.find(func(w p.Webhook) bool { return w.ResourceID == id })
}
