package config

import "github.com/spf13/viper"

// GRPCConfig holds gRPC server configuration.
type GRPCConfig struct {
	Enable      bool
	Reflection  bool
	Host        string
	Port        int
	TLSEnabled  bool
	TLSCertFile string
	TLSKeyFile  string
}

func loadGRPCConfig() (GRPCConfig, error) {
	return GRPCConfig{
		Enable:      viper.GetBool("GRPC_ENABLE"),
		Reflection:  viper.GetBool("GRPC_REFLECTION"),
		Host:        viper.GetString("GRPC_HOST"),
		Port:        viper.GetInt("GRPC_PORT"),
		TLSEnabled:  viper.GetBool("GRPC_TLS_ENABLED"),
		TLSCertFile: viper.GetString("GRPC_TLS_CERT_FILE"),
		TLSKeyFile:  viper.GetString("GRPC_TLS_KEY_FILE"),
	}, nil
}
