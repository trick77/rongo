package redact

import (
	"strings"
	"testing"
)

func TestRedact_configLines(t *testing.T) {
	cases := []struct {
		name, path, in, want string
	}{
		{"jasypt value on any key", "app.properties", "spring.datasource.url=ENC(abc123def)", "spring.datasource.url=<redacted>"},
		{"password key, plaintext", "app.properties", "spring.datasource.password=hunter2", "spring.datasource.password=<redacted>"},
		{"password key, placeholder kept", "app.properties", "jasypt.encryptor.password=${MASTER_KEY}", "jasypt.encryptor.password=${MASTER_KEY}"},
		{"password key, empty value untouched", "app.properties", "spring.mail.password=", "spring.mail.password="},
		{"consumer key inside camel case", "app.properties", "esb.consumerKey=59dfa0b", "esb.consumerKey=<redacted>"},
		{"kebab consumer key", "app.properties", "acme.esb-consumer-key=59dfa0b", "acme.esb-consumer-key=<redacted>"},
		{"keystore password", "app.properties", "acme.jwtKeystorePassword=ENC(x)", "acme.jwtKeystorePassword=<redacted>"},
		{"bare key is not secret", "app.properties", "spring.kafka.producer.key-serializer=org.apache.kafka.common.serialization.StringSerializer", "spring.kafka.producer.key-serializer=org.apache.kafka.common.serialization.StringSerializer"},
		{"keystore path stays", "app.properties", "acme.jwtKeystorePath=file:/app/certs/store.jks", "acme.jwtKeystorePath=file:/app/certs/store.jks"},
		{"jaas line carries a password", "app.properties", `spring.kafka.properties.sasl.jaas.config=org.apache.kafka.common.security.plain.PlainLoginModule required username="svc" password="pw";`, "spring.kafka.properties.sasl.jaas.config=<redacted>"},
		{"comment untouched", "app.properties", "# password=notreally", "# password=notreally"},
		{"jwt value", "app.properties", "acme.client.assertion=eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0In0.abc", "acme.client.assertion=<redacted>"},
		{"base64 blob value", "app.properties", "acme.blob=QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVowMTIzNDU2Nzg5QUJDREVGR0g=", "acme.blob=<redacted>"},
		{"hex value", "app.properties", "acme.hmac=0123456789abcdef0123456789abcdef", "acme.hmac=<redacted>"},
		{"cron value stays", "app.properties", "acme.cron.send-digest=0 0 * ? * * *", "acme.cron.send-digest=0 0 * ? * * *"},
		{"credentials in a url", "app.properties", "spring.datasource.url=jdbc:postgresql://app:hunter2@db.example.invalid:5432/app", "spring.datasource.url=jdbc:postgresql://<redacted>@db.example.invalid:5432/app"},
		{"bare url line with credentials", "values.yaml", "  - https://svc:hunter2@upstream.example.invalid/path", "  - https://<redacted>@upstream.example.invalid/path"},
		{"json array url with credentials", "config.json", `    "https://svc:hunter2@upstream.example.invalid/path",`, `    "https://<redacted>@upstream.example.invalid/path",`},
		{"git sha under newTag stays", "kustomization.yaml", "    newTag: 3f2a9c1e5b7d4a6f8e0c2b1d9a7f6e5c4b3a2d1e", "    newTag: 3f2a9c1e5b7d4a6f8e0c2b1d9a7f6e5c4b3a2d1e"},
		{"digest under image stays", "deployment.yaml", "        image: registry.example.invalid/x@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "        image: registry.example.invalid/x@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
		{"hex under a secret key still goes", "app.properties", "acme.api.token=0123456789abcdef0123456789abcdef", "acme.api.token=<redacted>"},
		{"env file with a stage suffix", ".env.prod", "SMTP_PASSWORD=hunter2", "SMTP_PASSWORD=<redacted>"},
		{"kustomization resource named task-scheduler stays", "kustomization.yaml", "  - task-scheduler-deployment.yaml", "  - task-scheduler-deployment.yaml"},
		{"comment starting with Basic stays", "app.conf", "# Basic settings for prod", "# Basic settings for prod"},
		{"disk-pressure stays", "kustomization.yaml", "  - disk-pressure-monitor.yaml", "  - disk-pressure-monitor.yaml"},
		{"url without credentials stays", "app.properties", "spring.datasource.url=jdbc:postgresql://db.example.invalid:5432/app", "spring.datasource.url=jdbc:postgresql://db.example.invalid:5432/app"},
		{"basic auth value", "values.yaml", "  authorization: Basic YWJjOmRlZg==", "  authorization: <redacted>"},
		{"bearer value", ".env", "AUTH=Bearer abc.def", "AUTH=<redacted>"},
		{"aws key id value", "config.ini", "aws_access_key_id = AKIAIOSFODNN7EXAMPLE", "aws_access_key_id = <redacted>"},        // ship:allow-secret: invented fixture
		{"vendor token prefix", "app.properties", "forge.pat=ghp_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8", "forge.pat=<redacted>"}, // ship:allow-secret: invented fixture
		{"access key name", "app.properties", "storage.accessKey=abc", "storage.accessKey=<redacted>"},
		{"passphrase name", "app.properties", "ssh.passphrase=abc", "ssh.passphrase=<redacted>"},
		{"pass as a segment", "app.properties", "acme.api.pass=abc", "acme.api.pass=<redacted>"},
		{"pass inside bypass stays", "app.properties", "proxy.bypass=localhost", "proxy.bypass=localhost"},
		{"key as the last segment", "app.properties", "acme.maps.key=abc", "acme.maps.key=<redacted>"},
		{"key as a camel segment", "app.properties", "acme.mapsKey=abc", "acme.mapsKey=<redacted>"},
		{"key as the only segment is a name", "deployment.yaml", "        key: application.properties", "        key: application.properties"},
		{"keystore is not key", "app.properties", "acme.keystore=file:/x", "acme.keystore=file:/x"},
		{"german password", "app.properties", "acme.link.passwort=abc", "acme.link.passwort=<redacted>"},
		{"fixed session id", "app.properties", "acme.authz.fixed-session-id=6f1c2b3a-0000-4000-8000-000000000000", "acme.authz.fixed-session-id=<redacted>"},
		{"session in a logging key stays", "app.properties", "spring.jpa.properties.hibernate.session.events.log.LOG_QUERIES_SLOWER_THAN_MS=100", "spring.jpa.properties.hibernate.session.events.log.LOG_QUERIES_SLOWER_THAN_MS=100"},
		{"nginx header line without a key", "nginx.conf", `    proxy_set_header Authorization "Basic YWJjOmRlZjEyMw==";`, `    proxy_set_header Authorization "<redacted>";`},
		{"nginx line without a credential stays", "nginx.conf", `    proxy_set_header Host $host;`, `    proxy_set_header Host $host;`},
		{"url credentials mid-line without a key", "nginx.conf", `    proxy_pass https://svc:hunter2@upstream.example.invalid/;`, `    proxy_pass https://<redacted>@upstream.example.invalid/;`},
		{"jasypt mid-line without a key", "app.conf", `export DB_URL_WITH_ENC "x ENC(abc) y"`, `export DB_URL_WITH_ENC "x <redacted> y"`},
		{"image name with long path stays", "kustomization.yaml", "  - name: registry.example.invalid/team-public/product/product-intranet-service", "  - name: registry.example.invalid/team-public/product/product-intranet-service"},
		{"url with long path stays", "app.properties", "acme.nexus=https://nexus.example.invalid/content/groups/public/ch/acme/stager2/maven-metadata.xml", "acme.nexus=https://nexus.example.invalid/content/groups/public/ch/acme/stager2/maven-metadata.xml"},
		{"yaml key", "values.yaml", "  dbPassword: hunter2", "  dbPassword: <redacted>"},
		{"yaml quoted value", "values.yaml", `  token: "abc"`, `  token: "<redacted>"`},
		{"yaml list item", "values.yaml", "  - apiKey: abc", "  - apiKey: <redacted>"},
		{"yaml placeholder kept", "values.yaml", "  password: ${DB_PASSWORD}", "  password: ${DB_PASSWORD}"},
		{"json quoted key", "config.json", `  "password": "hunter2",`, `  "password": "<redacted>",`},
		{"json bare key stays", "config.json", `  "port": 8080,`, `  "port": 8080,`},
		{"env file", ".env", "API_TOKEN=abc", "API_TOKEN=<redacted>"},
		{"toml", "config.toml", `secret = "abc"`, `secret = "<redacted>"`},
		{"java is not touched", "Config.java", `String password = System.getenv("PW");`, `String password = System.getenv("PW");`},
		{"go is not touched", "main.go", `password := os.Getenv("PW")`, `password := os.Getenv("PW")`},
		{"markdown is not touched", "README.md", "password=hunter2", "password=hunter2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := string(Redact(c.path, []byte(c.in)))
			if got != c.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", c.in, got, c.want)
			}
		})
	}
}

func TestRedact_yamlBlockScalar(t *testing.T) {
	in := strings.Join([]string{
		"data:",
		"  privateKey: |",
		"    line one",
		"    line two",
		"  other: keep",
		"  note: >-",
		"    folded",
		"top: keep",
	}, "\n")
	want := strings.Join([]string{
		"data:",
		"  privateKey: <redacted>",
		"  other: keep",
		"  note: >-",
		"    folded",
		"top: keep",
	}, "\n")
	if got := string(Redact("secret.yaml", []byte(in))); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRedact_keepsLineCount(t *testing.T) {
	in := "a=1\npassword=x\nb=2\n"
	got := string(Redact("x.properties", []byte(in)))
	if strings.Count(got, "\n") != 3 {
		t.Fatalf("line count changed: %q", got)
	}
	if !strings.HasSuffix(got, "b=2\n") {
		t.Fatalf("trailing newline lost: %q", got)
	}
}

func TestRedact_crlf(t *testing.T) {
	got := string(Redact("x.properties", []byte("password=x\r\nb=2\r\n")))
	if got != "password=<redacted>\r\nb=2\r\n" {
		t.Fatalf("got %q", got)
	}
}

func TestRedact_untouchedBodyIsReturnedAsIs(t *testing.T) {
	in := []byte("a=1\nb=2\n")
	if got := Redact("x.properties", in); string(got) != string(in) {
		t.Fatalf("got %q", got)
	}
}

func TestIsConfigPath(t *testing.T) {
	for p, want := range map[string]bool{
		"a/b/application.properties": true, "x.yaml": true, "x.yml": true, ".env": true,
		"x.json": true, "x.toml": true, "x.ini": true, "nginx.conf": true, "deploy/.env.prod": true, ".env.local": true,
		"Main.java": false, "main.go": false, "README.md": false, "x.jks": false,
	} {
		if got := IsConfigPath(p); got != want {
			t.Errorf("IsConfigPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestSecretManifest(t *testing.T) {
	cases := map[string]bool{
		"apiVersion: v1\nkind: Secret\nmetadata:\n  name: x\n":                            true,
		"apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nspec:\n  encryptedData:\n": true,
		"apiVersion: apps/v1\nkind: Deployment\n":                                         false,
		"kind: Kustomization\nsecretGenerator:\n":                                         false,
		"  kind: Secret\n": false,
	}
	for in, want := range cases {
		if got := SecretManifest("x.yaml", []byte(in)); got != want {
			t.Errorf("SecretManifest(%q) = %v, want %v", in, got, want)
		}
	}
	if SecretManifest("x.properties", []byte("kind: Secret\n")) {
		t.Error("a properties file is not a manifest")
	}
}

// TestRedact_moreShapes are the shapes a first audit found leaving the
// machine: each one an invented value, each one a line the corpus really
// carries somewhere.
func TestRedact_moreShapes(t *testing.T) {
	cases := []struct {
		name, path, in, want string
	}{
		{"kubernetes env pair", "deployment.yaml",
			"        - name: DB_PASSWORD\n          value: hunter2\n        - name: DB_HOST\n          value: db",
			"        - name: DB_PASSWORD\n          value: <redacted>\n        - name: DB_HOST\n          value: db"},
		{"kubernetes env pair with a placeholder stays", "deployment.yaml",
			"        - name: DB_PASSWORD\n          value: ${DB_PASSWORD}",
			"        - name: DB_PASSWORD\n          value: ${DB_PASSWORD}"},
		{"kubernetes env pair from a secret stays", "deployment.yaml",
			"        - name: DB_PASSWORD\n          valueFrom:\n            secretKeyRef:\n              name: db\n              key: password",
			"        - name: DB_PASSWORD\n          valueFrom:\n            secretKeyRef:\n              name: db\n              key: password"},
		{"single-quoted yaml key", "values.yaml", "'password': hunter2", "'password': <redacted>"},
		{"exported env", ".env", "export API_TOKEN=abc", "export API_TOKEN=<redacted>"},
		{"minified json", "config.json", `{"db":{"user":"app","password":"hunter2"}}`, `{"db":{"user":"app","password":"<redacted>"}}`},
		{"yaml flow mapping", "values.yaml", "db: {user: app, password: hunter2}", "db: {user: app, password: <redacted>}"},
		{"json pairs sharing a line", "config.json", `  "user": "admin", "password": "hunter2hunter2"`, `  "user": "admin", "password": "<redacted>"`},
		{"json pairs sharing a line, key first", "config.json", `"db": "main", "apiKey": "abcd1234efgh",`, `"db": "main", "apiKey": "<redacted>",`},
		{"json pairs sharing a line, first value a credential", "config.json",
			`"note": "0123456789abcdef0123456789abcdef", "password": "x"`, `"note": "<redacted>", "password": "<redacted>"`},
		{"a comma in a yaml string is not a second pair", "values.yaml", `args: "--user=app, token: abc"`, `args: "--user=app, token: abc"`},
		{"properties with a space separator", "app.properties", "db.password hunter2", "db.password <redacted>"},
		{"properties space separator, plain value stays", "app.properties", "db.host localhost", "db.host localhost"},
		{"npmrc auth token", ".npmrc", "//registry.npmjs.org/:_authToken=npm_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9", "//registry.npmjs.org/:_authToken=<redacted>"},
		{"npmrc registry line stays", ".npmrc", "registry=https://registry.npmjs.org/", "registry=https://registry.npmjs.org/"},
		{"tfvars", "prod.tfvars", `db_password = "hunter2"`, `db_password = "<redacted>"`},
		{"cfg", "app.cfg", "secret_key = abc", "secret_key = <redacted>"},
		{"maven settings password element", "settings.xml", "      <password>hunter2</password>", "      <password><redacted></password>"},
		{"spring xml named property", "beans.xml", `  <property name="password" value="hunter2"/>`, `  <property name="password" value="<redacted>"/>`},
		{"spring xml other property stays", "beans.xml", `  <property name="url" value="jdbc:h2:mem:test"/>`, `  <property name="url" value="jdbc:h2:mem:test"/>`},
		{"xml attribute", "beans.xml", `<bean id="ds" password="hunter2" user="app"/>`, `<bean id="ds" password="<redacted>" user="app"/>`},
		{"web.config app setting", "web.config", `    <add key="ApiToken" value="abc" />`, `    <add key="ApiToken" value="<redacted>" />`},
		{"comment with an inline key stays", "app.conf", "# password=notreally", "# password=notreally"},
		{"npm token value under any key", "app.properties", "forge.pat=npm_A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9", "forge.pat=<redacted>"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := string(Redact(c.path, []byte(c.in)))
			if got != c.want {
				t.Fatalf("Redact(%q)\n got: %q\nwant: %q", c.in, got, c.want)
			}
		})
	}
}

func TestSecretManifest_quotedKind(t *testing.T) {
	if !SecretManifest("secret.yaml", []byte("apiVersion: v1\nkind: \"Secret\"\ndata:\n  x: eQ==\n")) {
		t.Error("a quoted kind is still a Secret")
	}
}

func TestSecretKey(t *testing.T) {
	for key, want := range map[string]bool{
		"token": true, "password": true, "db.password": true, "client_secret": true, "api_key": true,
		"X-Api-Key": true, "apiKey": true, "credential": true,
		"tokens": false, "max_tokens": false, "token_count": false, "token_env": false, "token_auth": false,
		"repo": false, "err": false,
	} {
		if got := SecretKey(key); got != want {
			t.Errorf("SecretKey(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestText(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain text stays", "repo indexed in 2.5s", "repo indexed in 2.5s"},
		{"a word after bearer stays", "token_auth bearer sends no username", "token_auth bearer sends no username"},
		{"url credentials", "clone https://svc:hunter2@git.example.invalid/a.git: exit 128",
			"clone https://<redacted>@git.example.invalid/a.git: exit 128"},
		{"bearer header", "upstream said Authorization: Bearer abcdefghij0123456789.xyz then closed",
			"upstream said Authorization: <redacted> then closed"},
		{"basic header", "Authorization: Basic dXNlcjpwYXNzd29yZA==", "Authorization: <redacted>"},
		{"jwt", "id_token eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxIn0.c2ln rejected",
			"id_token <redacted> rejected"},
		{"keyed value", `upstream body {"api_key":"k-not-real-1234"}`, `upstream body {"api_key":"<redacted>"}`},
		{"github token", "token ghp_" + strings.Repeat("a1", 18) + " refused", "token <redacted> refused"},
		{"hyphenated sk key", "x-api-key: sk-ant-api03-" + strings.Repeat("Zx9", 10), "x-api-key: <redacted>"},
		{"sk word stays", "sk-learn", "sk-learn"},
		{"aws key id", "AKIA" + strings.Repeat("AB12", 4), "<redacted>"},
		{"pem header", "-----BEGIN RSA PRIVATE KEY-----", "<redacted>"},
	}
	for _, c := range cases {
		if got := Text(c.in); got != c.want {
			t.Errorf("%s: Text(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}
