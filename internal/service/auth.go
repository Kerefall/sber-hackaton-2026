package service

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/pulse/career-assistant/internal/domain"
)

type Claims struct {
	UserID string          `json:"uid"`
	Role   domain.UserRole `json:"role"`
	jwt.RegisteredClaims
}

type AuthResult struct {
	Token     string       `json:"token"`
	ExpiresAt time.Time    `json:"expires_at"`
	User      *domain.User `json:"user"`
}

func (s *Service) Register(ctx context.Context, email, password, fullName string) (*AuthResult, error) {
	email = strings.TrimSpace(strings.ToLower(email))
	if _, err := mail.ParseAddress(email); err != nil {
		return nil, fmt.Errorf("%w: некорректный email", domain.ErrValidation)
	}
	if len(password) < 8 {
		return nil, fmt.Errorf("%w: пароль должен быть не короче 8 символов", domain.ErrValidation)
	}
	u, err := s.createUser(ctx, email, password, fullName, domain.RoleStudent)
	if err != nil {
		return nil, err
	}
	return s.issue(u)
}

func (s *Service) createUser(ctx context.Context, email, password, fullName string, role domain.UserRole) (*domain.User, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	u := &domain.User{Email: email, PasswordHash: string(hash), FullName: strings.TrimSpace(fullName), Role: role}
	if err := s.store.CreateUser(ctx, u); err != nil {
		if errors.Is(err, domain.ErrConflict) {
			return nil, fmt.Errorf("%w: пользователь с таким email уже существует", domain.ErrConflict)
		}
		return nil, err
	}
	return u, nil
}

// dummyHash — сравниваем пароль и для несуществующего email, чтобы время ответа
// не выдавало, зарегистрирован ли адрес.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("pulse-dummy-password"), bcrypt.DefaultCost)

func (s *Service) Login(ctx context.Context, email, password string) (*AuthResult, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	// защита от перебора паролей: не больше 10 попыток на email за 10 минут
	if !s.loginLimiter.Allow(ctx, email) {
		return nil, domain.ErrRateLimited
	}
	u, err := s.store.UserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
			return nil, domain.ErrUnauthorized
		}
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		return nil, domain.ErrUnauthorized
	}
	return s.issue(u)
}

func (s *Service) issue(u *domain.User) (*AuthResult, error) {
	exp := time.Now().Add(s.cfg.JWTTTL)
	claims := Claims{UserID: u.ID, Role: u.Role, RegisteredClaims: jwt.RegisteredClaims{
		Subject: u.ID, ExpiresAt: jwt.NewNumericDate(exp), IssuedAt: jwt.NewNumericDate(time.Now()), Issuer: "pulse-career",
	}}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.cfg.JWTSecret))
	if err != nil {
		return nil, err
	}
	return &AuthResult{Token: tok, ExpiresAt: exp, User: u}, nil
}

func (s *Service) ParseToken(token string) (*Claims, error) {
	c := &Claims{}
	_, err := jwt.ParseWithClaims(token, c, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return []byte(s.cfg.JWTSecret), nil
	}, jwt.WithIssuer("pulse-career"))
	if err != nil {
		return nil, domain.ErrUnauthorized
	}
	return c, nil
}

func (s *Service) Me(ctx context.Context, userID string) (*domain.User, error) {
	return s.store.UserByID(ctx, userID)
}

func (s *Service) ListUsers(ctx context.Context, role string, limit, offset int) ([]domain.User, error) {
	return s.store.ListUsers(ctx, role, limit, offset)
}

// CreateStaff — создание куратора, методиста или админа администратором.
func (s *Service) CreateStaff(ctx context.Context, email, password, fullName string, role domain.UserRole) (*domain.User, error) {
	if role != domain.RoleCurator && role != domain.RoleMethodist && role != domain.RoleAdmin && role != domain.RoleStudent {
		return nil, fmt.Errorf("%w: неизвестная роль", domain.ErrValidation)
	}
	if len(password) < 8 {
		return nil, fmt.Errorf("%w: пароль должен быть не короче 8 символов", domain.ErrValidation)
	}
	return s.createUser(ctx, strings.ToLower(strings.TrimSpace(email)), password, fullName, role)
}
