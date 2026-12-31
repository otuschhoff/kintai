package db

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/microsoft/go-mssqldb/integratedauth"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/otuschhoff/adkit/adcli"
)

const (
	krb5DefaultAuthTimeout = 10 * time.Second
	krb5MinAuthTimeout     = 1 * time.Second
	krb5MaxAuthTimeout     = 60 * time.Second
	mssqlDefaultPort       = 1433
	mssqlSPNPrefix         = "MSSQLSvc/"
)

//nolint:gochecknoinits // registers the adkit (otuschhoff/gokrb5/v9) Kerberos provider with go-mssqldb
func init() {
	provider := &krb5AuthProvider{pool: adcli.NewGSSAPIPool(adcli.GSSAPIPoolOptions{})}
	if err := integratedauth.SetIntegratedAuthenticationProvider(mssqlAuthKrb5, provider); err != nil {
		panic(fmt.Errorf("register %s integratedauth provider: %w", mssqlAuthKrb5, err))
	}
}

type krb5AuthProvider struct {
	pool *adcli.GSSAPIPool
}

//nolint:ireturn // implements go-mssqldb integratedauth.Provider signature
func (p *krb5AuthProvider) GetIntegratedAuthenticator(cfg msdsn.Config) (integratedauth.IntegratedAuthenticator, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, fmt.Errorf("%w: mssql host required for Kerberos SPN", ErrNilDB)
	}
	port := cfg.Port
	if port == 0 {
		port = mssqlDefaultPort
	}
	spn := strings.TrimSpace(cfg.ServerSPN)
	if spn == "" {
		spn = mssqlSPNPrefix + net.JoinHostPort(host, strconv.FormatUint(port, 10))
	}

	timeout := krb5DefaultAuthTimeout
	if cfg.DialTimeout > 0 {
		timeout = min(max(cfg.DialTimeout, krb5MinAuthTimeout), krb5MaxAuthTimeout)
	}

	keytab := strings.TrimSpace(cfg.Parameters[mssqlParamKrb5Keytab])
	realm := strings.TrimSpace(cfg.Parameters[mssqlParamKrb5Realm])
	krbConf := strings.TrimSpace(cfg.Parameters[mssqlParamKrb5Conf])

	opts := adcli.GSSAPIOptions{
		Client: adcli.ClientConfig{
			Domain: strings.ToLower(realm),
		},
		Credentials: adcli.CredentialConfig{
			Keytab:               keytab,
			Principal:            strings.TrimSpace(cfg.User),
			AllowFallback:        keytab == "",
			InferKeytabPrincipal: strings.TrimSpace(cfg.User) == "",
		},
		ConfigFile:      krbConf,
		CanonicalizeSPN: true,
		Timeout:         timeout,
	}

	var pool *adcli.GSSAPIPool
	if p != nil {
		pool = p.pool
	}
	return &krb5Auth{exchange: pool.NewExchange(opts, spn)}, nil
}

type krb5Auth struct {
	exchange *adcli.GSSAPIExchange
}

func (k *krb5Auth) InitialBytes() ([]byte, error) {
	if k == nil || k.exchange == nil {
		return nil, ErrNilDB
	}
	tok, err := k.exchange.Start()
	if err != nil {
		return nil, fmt.Errorf("krb5 initial token: %w", err)
	}
	return tok, nil
}

func (k *krb5Auth) NextBytes(in []byte) ([]byte, error) {
	if k == nil || k.exchange == nil {
		return nil, ErrNilDB
	}
	out, err := k.exchange.Step(in)
	if err != nil {
		return nil, fmt.Errorf("krb5 next token: %w", err)
	}
	return out, nil
}

func (k *krb5Auth) Free() {
	if k == nil || k.exchange == nil {
		return
	}
	k.exchange.Close()
}
