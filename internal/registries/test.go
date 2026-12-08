package registries

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const testTimeout = 20 * time.Second

var testClient = &http.Client{Timeout: testTimeout}

func Test(ctx context.Context, r Registry) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, testTimeout)
	defer cancel()

	host := r.Host()
	username, password := "", ""
	if !r.IsPublic() {
		username, password = r.Username, r.Password
		if r.IsAmazonECR() {
			token, err := ecrPassword(ctx, r)
			if err != nil {
				return "", err
			}
			username, password = "AWS", token
		}
	}
	return ping(ctx, host, username, password)
}

func (r Registry) Host() string {
	host, _, _ := strings.Cut(r.URL, "/")
	switch strings.ToLower(host) {
	case "docker.io", "index.docker.io", "hub.docker.com":
		return "registry-1.docker.io"
	}
	return host
}

func ping(ctx context.Context, host, username, password string) (string, error) {
	res, err := send(ctx, http.MethodGet, "https://"+host+"/v2/", username, password)
	if err != nil {
		return "", fmt.Errorf("Could not reach %s: %w", host, err)
	}
	defer res.Body.Close()

	switch res.StatusCode {
	case http.StatusOK:
		if username == "" {
			return "Connected. The registry is reachable.", nil
		}
		return "Connected. The credentials were accepted.", nil
	case http.StatusUnauthorized:
	default:
		return "", fmt.Errorf("The registry answered with HTTP %d. Check the registry URL.", res.StatusCode)
	}

	scheme, params := parseChallenge(res.Header.Get("WWW-Authenticate"))
	if scheme == "basic" {
		if username == "" {
			return "", errors.New("The registry requires credentials. Mark it as private and add a username and password.")
		}
		return "", errors.New("The registry rejected the username or password.")
	}
	if scheme != "bearer" || params["realm"] == "" {
		return "", errors.New("The registry asked for an unsupported authentication method.")
	}

	realm, err := url.Parse(params["realm"])
	if err != nil {
		return "", errors.New("The registry returned an invalid token URL.")
	}
	query := realm.Query()
	if params["service"] != "" {
		query.Set("service", params["service"])
	}
	if username != "" {
		query.Set("account", username)
	}
	realm.RawQuery = query.Encode()

	tokenRes, err := send(ctx, http.MethodGet, realm.String(), username, password)
	if err != nil {
		return "", fmt.Errorf("Could not reach the token service at %s: %w", realm.Host, err)
	}
	defer tokenRes.Body.Close()

	switch tokenRes.StatusCode {
	case http.StatusOK:
		if username == "" {
			return "Connected. The registry allows anonymous access.", nil
		}
		return "Connected. The credentials were accepted.", nil
	case http.StatusUnauthorized, http.StatusForbidden:
		if username == "" {
			return "", errors.New("The registry does not allow anonymous access. Mark it as private and add credentials.")
		}
		return "", errors.New("The registry rejected the username or password.")
	}
	return "", fmt.Errorf("The token service answered with HTTP %d.", tokenRes.StatusCode)
}

func send(ctx context.Context, method, target, username, password string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "aura")
	if username != "" {
		req.SetBasicAuth(username, password)
	}
	res, err := testClient.Do(req)
	if err != nil {
		return nil, unwrapURLError(err)
	}
	return res, nil
}

func unwrapURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return errors.New("the connection timed out")
		}
		return urlErr.Err
	}
	return err
}

func parseChallenge(header string) (string, map[string]string) {
	params := map[string]string{}
	scheme, rest, _ := strings.Cut(strings.TrimSpace(header), " ")
	for rest != "" {
		key, value, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		key = strings.ToLower(strings.TrimSpace(strings.TrimLeft(key, ", ")))
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, `"`) {
			end := strings.Index(value[1:], `"`)
			if end < 0 {
				params[key] = value[1:]
				break
			}
			params[key] = value[1 : end+1]
			rest = value[end+2:]
		} else {
			v, next, _ := strings.Cut(value, ",")
			params[key] = strings.TrimSpace(v)
			rest = next
		}
	}
	return strings.ToLower(scheme), params
}

type ecrResponse struct {
	AuthorizationData []struct {
		AuthorizationToken string `json:"authorizationToken"`
	} `json:"authorizationData"`
	Message      string `json:"message"`
	MessageUpper string `json:"Message"`
}

func ecrPassword(ctx context.Context, r Registry) (string, error) {
	domain := "amazonaws.com"
	if strings.HasSuffix(r.Host(), ".amazonaws.com.cn") {
		domain = "amazonaws.com.cn"
	}
	endpoint := fmt.Sprintf("https://api.ecr.%s.%s/", r.AWSRegion, domain)
	body := []byte("{}")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921.GetAuthorizationToken")
	sum := sha256.Sum256(body)
	creds := aws.Credentials{AccessKeyID: r.AWSAccessKey, SecretAccessKey: r.AWSSecretKey}
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(sum[:]), "ecr", r.AWSRegion, time.Now().UTC()); err != nil {
		return "", fmt.Errorf("Signing the AWS request failed: %w", err)
	}

	res, err := testClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("Could not reach the ECR API in %s: %w", r.AWSRegion, unwrapURLError(err))
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("Reading the ECR response failed: %w", err)
	}
	var payload ecrResponse
	_ = json.Unmarshal(raw, &payload)

	if res.StatusCode != http.StatusOK {
		message := payload.Message
		if message == "" {
			message = payload.MessageUpper
		}
		if message == "" {
			message = fmt.Sprintf("HTTP %d", res.StatusCode)
		}
		return "", fmt.Errorf("AWS rejected the credentials: %s", message)
	}
	if len(payload.AuthorizationData) == 0 {
		return "", errors.New("AWS did not return an authorization token.")
	}
	decoded, err := base64.StdEncoding.DecodeString(payload.AuthorizationData[0].AuthorizationToken)
	if err != nil {
		return "", errors.New("AWS returned an invalid authorization token.")
	}
	_, password, ok := strings.Cut(string(decoded), ":")
	if !ok {
		return "", errors.New("AWS returned an invalid authorization token.")
	}
	return password, nil
}
