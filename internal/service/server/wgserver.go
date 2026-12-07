// Copyright (c) 2026 nullata
// SPDX-License-Identifier: Elastic-2.0
// License: https://www.elastic.co/licensing/elastic-license

package server

import (
	"fmt"
	"log"
	"strings"

	"nullguard/internal/api/http/models"
	"nullguard/internal/domain"
	"nullguard/internal/infrastructure/config"
	database "nullguard/internal/infrastructure/database"
	"nullguard/internal/pkg/constants"
	"nullguard/internal/pkg/httputil"
	"nullguard/internal/pkg/validation"
	"nullguard/internal/repository"
	utils "nullguard/internal/service/wireguard"
)

// GetServerList retrieves a basic list of servers
func GetServerList() ([]models.ServerBasic, error) {
	return repository.FetchServerBaseList()
}

// GetServerByID retrieves a server by its ID
func GetServerByID(id int) (domain.Server, error) {
	return repository.FetchServerByID(id)
}

// GetFullServerList retrieves the complete list of servers
func GetFullServerList() ([]domain.Server, error) {
	return repository.FetchServerList()
}

// GetServerByIDAndKeys retrieves a server by ID and validates keys
func GetServerByIDAndKeys(id int, publicKey, privateKey string) (domain.Server, error) {
	return repository.FindServerByIdAndKeys(id, publicKey, privateKey)
}

// GetServerByIDAndInterfaceName retrieves a server by ID and validates interface name
func GetServerByIDAndInterfaceName(id int, interfaceName string) (domain.Server, error) {
	return repository.FindServerByIdAndInterfaceName(id, interfaceName)
}

// CreateServer creates a new server in the database
func CreateServer(server domain.Server) error {
	return repository.CreateServer(server)
}

func buildServerObj(interfaceName, comment, address, publicKey, privateKey,
	postUp, postDown, wanAddress, supernetCidr, bridgeNetworks string, id *int, port int, defaultKeepAlive *int, autoRestart bool) domain.Server {

	// pointers for optional fields like PostUp, PostDown, SupernetCIDR, and BridgeNetworks
	var postUpPtr, postDownPtr, supernetCidrPtr, bridgeNetworksPtr *string
	if postUp != "" {
		postUpPtr = &postUp
	}
	if postDown != "" {
		postDownPtr = &postDown
	}
	if supernetCidr != "" {
		supernetCidrPtr = &supernetCidr
	}
	if bridgeNetworks != "" {
		bridgeNetworksPtr = &bridgeNetworks
	}

	server := domain.Server{
		InterfaceName:    interfaceName,
		Comment:          comment,
		Address:          address,
		Port:             port,
		PublicKey:        publicKey,
		PrivateKey:       privateKey,
		PostUp:           postUpPtr,
		PostDown:         postDownPtr,
		WANAddress:       wanAddress,
		SupernetCidr:     supernetCidrPtr,
		BridgeNetworks:   bridgeNetworksPtr,
		DefaultKeepalive: defaultKeepAlive, // use a pointer for DefaultKeepAlive if its not zero (or if zero is valid - just assign directly)
		AutoRestart:      autoRestart,
	}

	// if the ID is provided and valid, set it; otherwise, let the DB generate it
	if id != nil && *id > 0 {
		server.ID = uint(*id)
	}

	return server
}

// converts RawServerData to a Server struct
func ConvertRawToServer(rawData models.RawServerData) (domain.Server, error) {
	// convert Port from json.Number to int
	var port int64 = 0
	if rawData.Port != "" {
		var err error
		port, err = rawData.Port.Int64()
		if err != nil {
			log.Printf("Error converting port: %v", err)
			return domain.Server{}, err
		}
	}

	// convert DefaultKeepAlive from json.Number to int
	keepAlive, err := httputil.ConvertJsonNumToIntPtr(rawData.DefaultKeepAlive)
	if err != nil {
		return domain.Server{}, err
	}

	// check if rawData.ID is empty before trying to convert it
	idPtr, err := httputil.ConvertJsonNumToIntPtr(rawData.ID)
	if err != nil {
		return domain.Server{}, err
	}

	return buildServerObj(rawData.InterfaceName, rawData.Comment, rawData.Address,
		rawData.PublicKey, rawData.PrivateKey, rawData.PostUp, rawData.PostDown,
		rawData.WANAddress, rawData.SupernetCIDR, rawData.BridgeNetworks, idPtr, int(port), keepAlive, rawData.AutoRestart), nil
}

func BuildNewServerConf(port int, address string) (domain.Server, error) {
	defaultName := "my-wg-server"
	defaultComment := ""

	defaultSupernetCidr := config.GetEnv("WG_SERVER_DEFAULT_SUPERNET", "")
	defaultKeepAlive := config.GetEnvInt("WG_SERVER_DEFAULT_KEEPALIVE", constants.DefaultWgServerKeepalive)

	defaultHostNetworkInterface, err := getDefaultInterface()
	if err != nil {
		return domain.Server{}, fmt.Errorf("failed to get default interface: %w", err)
	}
	log.Printf("Create new server - Default network interface detected: %s", defaultHostNetworkInterface)

	defaultPostUp := fmt.Sprintf(postUpTemplate, defaultName, defaultName, defaultHostNetworkInterface)
	defaultPostDown := fmt.Sprintf(postDownTemplate, defaultName, defaultName, defaultHostNetworkInterface)

	wanAddress, err := getWANAddress()
	if err != nil {
		log.Printf("Error fetching WAN address: %v", err)
		wanAddress = "1.2.3.4" // set a w/e default value
	}

	privateKey, publicKey, err := utils.GenerateWgKeys("server")
	if err != nil {
		return domain.Server{}, fmt.Errorf("failed to generate server keys: %w", err)
	}

	return buildServerObj(defaultName, defaultComment, address, publicKey, privateKey, defaultPostUp,
		defaultPostDown, wanAddress, defaultSupernetCidr, "", nil, port, &defaultKeepAlive, false), nil
}

func BuildDefaultServerConf() (domain.Server, error) {
	// setup defaults
	defaultName := config.GetEnv("WG_SERVER_DEFAULT_NAME", "")
	defaultComment := config.GetEnv("WG_SERVER_DEFAULT_COMMENT", "")
	defaultAddress := config.GetEnv("WG_SERVER_DEFAULT_ADDR", "")
	defaultPort := config.GetEnvInt("WG_SERVER_DEFAULT_PORT", constants.DefaultWgServerPort)
	defaultSupernetCidr := config.GetEnv("WG_SERVER_DEFAULT_SUPERNET", "")
	defaultKeepAlive := config.GetEnvInt("WG_SERVER_DEFAULT_KEEPALIVE", constants.DefaultWgServerKeepalive)

	defaultHostNetworkInterface, err := getDefaultInterface()
	if err != nil {
		return domain.Server{}, fmt.Errorf("failed to get default interface: %w", err)
	}
	log.Printf("Create new server - Default network interface detected: %s", defaultHostNetworkInterface)

	defaultPostUp := fmt.Sprintf(postUpTemplate, defaultName, defaultName, defaultHostNetworkInterface)
	defaultPostDown := fmt.Sprintf(postDownTemplate, defaultName, defaultName, defaultHostNetworkInterface)

	wanAddress, err := getWANAddress()
	if err != nil {
		log.Printf("Error fetching WAN address: %v", err)
		wanAddress = "1.2.3.4" // set a w/e default value
	}

	privateKey, publicKey, err := utils.GenerateWgKeys("server")
	if err != nil {
		return domain.Server{}, fmt.Errorf("failed to generate server keys: %w", err)
	}

	return buildServerObj(defaultName, defaultComment, defaultAddress, publicKey, privateKey, defaultPostUp,
		defaultPostDown, wanAddress, defaultSupernetCidr, "", nil, defaultPort, &defaultKeepAlive, false), nil
}

func Validate(server *domain.Server) error {
	server.InterfaceName = strings.TrimSpace(server.InterfaceName)
	server.PrivateKey = strings.TrimSpace(server.PrivateKey)
	server.PublicKey = strings.TrimSpace(server.PublicKey)
	server.Address = strings.TrimSpace(server.Address)
	server.WANAddress = strings.TrimSpace(server.WANAddress)

	if server.InterfaceName == "" {
		return fmt.Errorf("Interface Name cannot be empty")
	}

	if !validation.AllowedNameRegex.MatchString(server.InterfaceName) {
		return fmt.Errorf("Server name can only contain alphanumeric characters, dots (.), dashes (-), and underscores (_)")
	}

	if len(server.InterfaceName) > 15 {
		return fmt.Errorf("Interface Name must be 15 characters or fewer (Linux interface name limit)")
	}

	if server.PrivateKey == "" || server.PublicKey == "" {
		return fmt.Errorf("Public and Private keys cannot be empty")
	}

	if strings.Contains(server.PublicKey, " ") {
		return fmt.Errorf("Public key must not contain spaces")
	}

	if strings.Contains(server.PrivateKey, " ") {
		return fmt.Errorf("Private key must not contain spaces")
	}

	// single-line enforcement for values embedded verbatim into the
	// generated conf: a newline here injects live config directives that
	// wg-quick executes as root (#19). Keys are checked because a payload
	// like "k\nAddress=1.2.3.4/32" contains no space and slips past the
	// space guards. PostUp/PostDown are deliberately NOT restricted:
	// multi-line command blocks are their purpose (the built-in default
	// template spans three lines); they remain the admin-set root-exec
	// field by design.
	if err := validation.ValidateSingleLine("Comment", server.Comment); err != nil {
		return err
	}
	if err := validation.ValidateSingleLine("Public key", server.PublicKey); err != nil {
		return err
	}
	if err := validation.ValidateSingleLine("Private key", server.PrivateKey); err != nil {
		return err
	}

	if server.Address == "" || server.WANAddress == "" {
		return fmt.Errorf("Address and WAN Address cannot be empty")
	}

	if err := validation.ValidateIP(server.WANAddress); err != nil {
		return err
	}

	if _, err := validation.ValidateCIDR(server.Address); err != nil {
		return err
	}

	if server.Port == 0 {
		return fmt.Errorf("Server port set to %d. A valid server port is required", server.Port)
	}

	if server.SupernetCidr != nil {
		for _, c := range validation.SplitCidrCsv(*server.SupernetCidr) {
			if _, err := validation.ValidateCIDR(c); err != nil {
				return err
			}
		}
	}

	if server.BridgeNetworks != nil {
		for _, c := range validation.SplitCidrCsv(*server.BridgeNetworks) {
			if _, err := validation.ValidateCIDR(c); err != nil {
				return err
			}
		}
	}

	if server.DefaultKeepalive != nil {
		if *server.DefaultKeepalive < 0 {
			return fmt.Errorf("Default keepalive cannot be negative")
		}
		if *server.DefaultKeepalive > 600 {
			return fmt.Errorf("Default keepalive cannot exceed 600 seconds")
		}
	}

	conflictingServers, err := repository.FindConflictingServers(*server)
	if err != nil {
		return fmt.Errorf("Error validating unique server properties: %v", err)
	}

	for _, conflictingServer := range conflictingServers {
		if conflictingServer.ID != server.ID {
			if conflictingServer.Address == server.Address {
				return fmt.Errorf("A server with the specified address already exists: %s", conflictingServer.InterfaceName)
			}
			if conflictingServer.InterfaceName == server.InterfaceName {
				return fmt.Errorf("A server with the specified interface name already exists: %s", conflictingServer.InterfaceName)
			}
			if conflictingServer.Port == server.Port {
				return fmt.Errorf("A server with the specified port already exists: %s", conflictingServer.InterfaceName)
			}
		}
	}

	return nil
}

func ValidateDeployData(deployData models.DeployData) (*int, error) {
	if strings.TrimSpace(deployData.InterfaceName) == "" {
		return nil, fmt.Errorf("Interface name cannot be empty")
	}

	var idPtr *int
	if deployData.ID.String() != "" {
		// convert ID to an int64
		id, err := deployData.ID.Int64()
		if err != nil {
			log.Printf("Error converting id: %v", err)
			return nil, fmt.Errorf("Invalid deployment request Id")
		}

		// convert id to *int if its valid
		if id > 0 {
			idValue := int(id)
			idPtr = &idValue
		}
	}
	if idPtr == nil {
		// Destructive operations require both a serverId and a matching
		// interfaceName; callers dereference the result unconditionally, so
		// a missing or non-positive id must be a 400, not a nil deref (#21).
		return nil, fmt.Errorf("Server id is required")
	}
	return idPtr, nil
}

// UpdateServerIfOwned writes the edited fields as a column-scoped UPDATE
// conditioned on the row still being owned by this instance (hosted_on IS
// NULL OR = me) (#37). Never a whole-row Save: a stale in-memory copy must
// not clobber a concurrent claim (and hosted_on never rides along). If the
// owner changed under us the update matches nothing and we re-read the row
// to report the current state as an ownership error.
func UpdateServerIfOwned(oldServer *domain.Server, newServer domain.Server) error {
	// update fields using the helper function
	database.UpdateFieldIfChanged(&oldServer.InterfaceName, newServer.InterfaceName)
	database.UpdateFieldIfChanged(&oldServer.Comment, newServer.Comment)
	database.UpdateFieldIfChanged(&oldServer.Address, newServer.Address)
	database.UpdateFieldIfChanged(&oldServer.Port, newServer.Port)

	database.UpdatePointerFieldIfChanged(&oldServer.PostUp, newServer.PostUp)
	database.UpdatePointerFieldIfChanged(&oldServer.PostDown, newServer.PostDown)
	database.UpdateFieldIfChanged(&oldServer.WANAddress, newServer.WANAddress)
	database.UpdatePointerFieldIfChanged(&oldServer.SupernetCidr, newServer.SupernetCidr)
	database.UpdatePointerFieldIfChanged(&oldServer.BridgeNetworks, newServer.BridgeNetworks)
	database.UpdatePointerFieldIfChanged(&oldServer.DefaultKeepalive, newServer.DefaultKeepalive)
	database.UpdateFieldIfChanged(&oldServer.AutoRestart, newServer.AutoRestart)

	values := map[string]interface{}{
		"interface_name":    oldServer.InterfaceName,
		"comment":           oldServer.Comment,
		"address":           oldServer.Address,
		"port":              oldServer.Port,
		"public_key":        oldServer.PublicKey,
		"private_key":       oldServer.PrivateKey,
		"post_up":           oldServer.PostUp,
		"post_down":         oldServer.PostDown,
		"wan_address":       oldServer.WANAddress,
		"supernet_cidr":     oldServer.SupernetCidr,
		"bridge_networks":   oldServer.BridgeNetworks,
		"default_keepalive": oldServer.DefaultKeepalive,
		"auto_restart":      oldServer.AutoRestart,
	}

	ok, err := repository.UpdateServerColumns(oldServer.ID, config.InstanceName(), values)
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	return explainLostWrite(int(oldServer.ID))
}

// explainLostWrite reports why an owner-conditioned write matched nothing:
// the row was deleted (error) or its owner changed under us (the 409
// ownership refusal). Shared by the update/auto-restart/delete paths (#37).
func explainLostWrite(serverID int) error {
	var cur domain.Server
	if err := database.DB.Select("hosted_on").First(&cur, serverID).Error; err != nil {
		return fmt.Errorf("server %d no longer exists", serverID)
	}
	return AssertServerOwnership(cur)
}

func DeleteServer(server *domain.Server) error {
	return repository.DeleteServer(server)
}
