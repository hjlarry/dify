package domain

import "context"

const TiDBBatchSize = 20

// IdleTiDB belongs to the unassigned reserve. A password is needed only
// during creation. Status queries carry no database credentials.
type IdleTiDB struct {
	ID, Name, ClusterID, Account, Endpoint string
	Password                               string `json:"-"`
}

type TiDBProvisioner interface {
	TiDBClusters
	CreateBatch(context.Context, []IdleTiDB) ([]IdleTiDB, error)
}

type TiDBStatus func(context.Context, []IdleTiDB) ([]IdleTiDB, error)
