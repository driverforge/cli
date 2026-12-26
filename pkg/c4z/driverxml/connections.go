package driverxml

import (
	"fmt"
	"strconv"
	"strings"
)

// networkConnectionType is <type> 4, which Control4 uses for every network
// connection.
const networkConnectionType = "4"

// NetworkConnection is a network connection driver.xml declares: a binding
// whose address a dealer sets in Composer's Connections tab.
type NetworkConnection struct {
	Binding int
	Name    string
	Ports   []NetworkPort
}

// NetworkPort is one port of a network connection. Type is the class it is
// declared under, such as TCP, UDP or SSL; AutoConnect is whether Director
// opens it by itself.
type NetworkPort struct {
	Number      int
	Type        string
	AutoConnect bool
}

// NetworkConnections returns the network connections driver.xml declares, in
// order. A connection without a whole-number id is skipped, as are ports
// without a valid number.
func NetworkConnections(src []byte) ([]NetworkConnection, error) {
	root, err := ParseTree(src)
	if err != nil {
		return nil, err
	}
	var out []NetworkConnection
	for _, c := range root.Child("connections").All("connection") {
		binding, err := strconv.Atoi(c.Value("id"))
		if err != nil || strings.TrimSpace(c.Value("type")) != networkConnectionType {
			continue
		}
		conn := NetworkConnection{Binding: binding, Name: c.Value("connectionname")}
		for _, class := range c.Child("classes").All("class") {
			for _, port := range class.Child("ports").All("port") {
				n, err := strconv.Atoi(port.Value("number"))
				if err != nil || n < 1 || n > 65535 {
					continue
				}
				conn.Ports = append(conn.Ports, NetworkPort{
					Number:      n,
					Type:        strings.ToUpper(class.Value("classname")),
					AutoConnect: parseXMLBool(port.Value("auto_connect")),
				})
			}
		}
		out = append(out, conn)
	}
	return out, nil
}

// FindNetworkConnection finds the network connection query names: by binding
// id, or by connection name without regard to case.
func FindNetworkConnection(conns []NetworkConnection, query string) (NetworkConnection, bool) {
	query = strings.TrimSpace(query)
	id, idErr := strconv.Atoi(query)
	for _, c := range conns {
		if (idErr == nil && c.Binding == id) || strings.EqualFold(c.Name, query) {
			return c, true
		}
	}
	return NetworkConnection{}, false
}

// NetworkConnectionNames lists each connection as "Name (binding)", for a
// message that says which a command can name.
func NetworkConnectionNames(conns []NetworkConnection) []string {
	out := make([]string, len(conns))
	for i, c := range conns {
		out[i] = fmt.Sprintf("%s (%d)", c.Name, c.Binding)
	}
	return out
}
