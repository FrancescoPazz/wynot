package state

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Ports from here up are handed out to clients at random and mean nothing.
const firstEphemeral = 32768

var services = map[int]string{
	80: "web server", 443: "web server", 1025: "mail catcher", 1433: "SQL Server", 1521: "Oracle", 2181: "ZooKeeper",
	2375: "Docker", 2379: "etcd", 3306: "MySQL", 4222: "NATS", 4566: "LocalStack", 5432: "PostgreSQL", 5433: "PostgreSQL",
	5672: "RabbitMQ", 6333: "Qdrant", 6379: "Redis", 7687: "Neo4j", 8086: "InfluxDB", 8123: "ClickHouse", 8200: "Vault",
	8500: "Consul", 9000: "MinIO", 9042: "Cassandra", 9092: "Kafka", 9200: "Elasticsearch", 11211: "Memcached",
	11434: "Ollama", 26257: "CockroachDB", 27017: "MongoDB",
}

func listeningPorts() []int {
	set := map[int]bool{}
	if runtime.GOOS == "linux" {
		for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			b, _ := os.ReadFile(f)
			parseProcNet(string(b), set)
		}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		out, _ := exec.CommandContext(ctx, "netstat", "-an", "-p", "tcp").Output()
		parseNetstat(string(out), set)
	}
	var ports []int
	for p := range set {
		if p > 0 && p < firstEphemeral {
			ports = append(ports, p)
		}
	}
	slices.Sort(ports)
	return ports
}

func parseProcNet(s string, set map[int]bool) {
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		_, port, _ := strings.Cut(f[1], ":")
		if p, err := strconv.ParseInt(port, 16, 32); err == nil {
			set[int(p)] = true
		}
	}
}

// parseNetstat reads lines such as "tcp4 0 0 127.0.0.1.5432 *.* LISTEN".
func parseNetstat(s string, set map[int]bool) {
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) < 6 || f[5] != "LISTEN" {
			continue
		}
		i := strings.LastIndexAny(f[3], ".:")
		if p, err := strconv.Atoi(f[3][i+1:]); err == nil {
			set[p] = true
		}
	}
}
