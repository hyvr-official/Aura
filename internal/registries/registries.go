package registries

import (
	"database/sql"
	"regexp"
	"strings"
	"time"
)

const (
	TypeGeneric   = "generic"
	TypeAmazonECR = "amazon_ecr"

	VisibilityPrivate = "private"
	VisibilityPublic  = "public"
)

type Option struct {
	Value string
	Label string
}

var Types = []Option{
	{Value: TypeGeneric, Label: "Generic"},
	{Value: TypeAmazonECR, Label: "Amazon ECR"},
}

type Registry struct {
	ID           int64
	Name         string
	Type         string
	Visibility   string
	URL          string
	Username     string
	Password     string
	AWSRegion    string
	AWSAccessKey string
	AWSSecretKey string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

var (
	hostPattern       = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._/-]*)?$`)
	ecrPrivatePattern = regexp.MustCompile(`^[0-9]{12}\.dkr\.ecr\.([a-z0-9-]+)\.amazonaws\.com(\.cn)?$`)
	ecrPublicPattern  = regexp.MustCompile(`^public\.ecr\.aws(/[a-z0-9._/-]+)?$`)
	regionPattern     = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
)

func (r Registry) IsPublic() bool {
	return r.Visibility == VisibilityPublic
}

func (r Registry) IsGeneric() bool {
	return r.Type == TypeGeneric
}

func (r Registry) IsAmazonECR() bool {
	return r.Type == TypeAmazonECR
}

func (r Registry) TypeLabel() string {
	return label(Types, r.Type)
}

func (r *Registry) Normalize() {
	if r.Visibility != VisibilityPublic {
		r.Visibility = VisibilityPrivate
	}
	r.Name = strings.TrimSpace(r.Name)
	r.Type = strings.TrimSpace(r.Type)
	r.URL = strings.TrimSpace(r.URL)
	r.URL = strings.TrimPrefix(r.URL, "https://")
	r.URL = strings.TrimPrefix(r.URL, "http://")
	r.URL = strings.TrimRight(r.URL, "/")
	r.Username = strings.TrimSpace(r.Username)
	r.AWSRegion = strings.TrimSpace(r.AWSRegion)
	r.AWSAccessKey = strings.TrimSpace(r.AWSAccessKey)
	r.AWSSecretKey = strings.TrimSpace(r.AWSSecretKey)
	if r.IsPublic() || !r.IsGeneric() {
		r.Username, r.Password = "", ""
	}
	if r.IsPublic() || !r.IsAmazonECR() {
		r.AWSRegion, r.AWSAccessKey, r.AWSSecretKey = "", "", ""
	}
}

func (r Registry) Validate() map[string]string {
	errs := map[string]string{}
	if r.Name == "" {
		errs["Name"] = "Name is required."
	}
	if !valid(Types, r.Type) {
		errs["Type"] = "Select a valid registry type."
	}
	switch {
	case r.URL == "":
		errs["URL"] = "Registry URL is required."
	case r.IsAmazonECR() && r.IsPublic():
		if !ecrPublicPattern.MatchString(r.URL) {
			errs["URL"] = "Use a public ECR URL, for example public.ecr.aws/alias."
		}
	case r.IsAmazonECR():
		if !ecrPrivatePattern.MatchString(r.URL) {
			errs["URL"] = "Use a private ECR URL, for example 123456789012.dkr.ecr.us-east-1.amazonaws.com."
		}
	default:
		if !hostPattern.MatchString(r.URL) {
			errs["URL"] = "Use a registry host, for example registry.example.com or ghcr.io."
		}
	}
	if r.IsPublic() {
		return errs
	}
	if r.IsGeneric() {
		if r.Username == "" {
			errs["Username"] = "Username is required."
		}
		if r.Password == "" {
			errs["Password"] = "Password is required."
		}
	}
	if r.IsAmazonECR() {
		if r.AWSRegion == "" {
			errs["AWSRegion"] = "AWS region is required."
		} else if !regionPattern.MatchString(r.AWSRegion) {
			errs["AWSRegion"] = "Use a valid AWS region, for example us-east-1."
		} else if m := ecrPrivatePattern.FindStringSubmatch(r.URL); m != nil && m[1] != r.AWSRegion {
			errs["AWSRegion"] = "The region must match the region in the registry URL (" + m[1] + ")."
		}
		if r.AWSAccessKey == "" {
			errs["AWSAccessKey"] = "AWS access key ID is required."
		}
		if r.AWSSecretKey == "" {
			errs["AWSSecretKey"] = "AWS secret access key is required."
		}
	}
	return errs
}

func (r *Registry) KeepSecrets(existing Registry) {
	if r.Password == "" {
		r.Password = existing.Password
	}
	if r.AWSSecretKey == "" {
		r.AWSSecretKey = existing.AWSSecretKey
	}
	r.Normalize()
}

func label(options []Option, value string) string {
	for _, o := range options {
		if o.Value == value {
			return o.Label
		}
	}
	return value
}

func valid(options []Option, value string) bool {
	for _, o := range options {
		if o.Value == value {
			return true
		}
	}
	return false
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

const columns = "id, name, type, visibility, url, username, password, aws_region, aws_access_key, aws_secret_key, created_at, updated_at"

type scanner interface {
	Scan(dest ...any) error
}

func scan(row scanner) (Registry, error) {
	var r Registry
	err := row.Scan(
		&r.ID, &r.Name, &r.Type, &r.Visibility, &r.URL,
		&r.Username, &r.Password,
		&r.AWSRegion, &r.AWSAccessKey, &r.AWSSecretKey,
		&r.CreatedAt, &r.UpdatedAt,
	)
	return r, err
}

func (s *Store) List() ([]Registry, error) {
	rows, err := s.db.Query("SELECT " + columns + " FROM registries ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Registry
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func (s *Store) Get(id int64) (Registry, error) {
	return scan(s.db.QueryRow("SELECT "+columns+" FROM registries WHERE id = ?", id))
}

func (s *Store) Create(r *Registry) error {
	now := time.Now().UTC()
	res, err := s.db.Exec(
		`INSERT INTO registries (name, type, visibility, url, username, password, aws_region, aws_access_key, aws_secret_key, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.Type, r.Visibility, r.URL, r.Username, r.Password, r.AWSRegion, r.AWSAccessKey, r.AWSSecretKey, now, now,
	)
	if err != nil {
		return err
	}
	r.ID, err = res.LastInsertId()
	r.CreatedAt, r.UpdatedAt = now, now
	return err
}

func (s *Store) Update(r *Registry) error {
	now := time.Now().UTC()
	res, err := s.db.Exec(
		`UPDATE registries SET name = ?, type = ?, visibility = ?, url = ?, username = ?, password = ?,
		aws_region = ?, aws_access_key = ?, aws_secret_key = ?, updated_at = ? WHERE id = ?`,
		r.Name, r.Type, r.Visibility, r.URL, r.Username, r.Password, r.AWSRegion, r.AWSAccessKey, r.AWSSecretKey, now, r.ID,
	)
	if err != nil {
		return err
	}
	r.UpdatedAt = now
	return affected(res)
}

func (s *Store) Delete(id int64) error {
	res, err := s.db.Exec("DELETE FROM registries WHERE id = ?", id)
	if err != nil {
		return err
	}
	return affected(res)
}

func affected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
