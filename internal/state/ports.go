package state

import "slices"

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
	listening(set)
	var ports []int
	for p := range set {
		if p > 0 && p < firstEphemeral {
			ports = append(ports, p)
		}
	}
	slices.Sort(ports)
	return ports
}
