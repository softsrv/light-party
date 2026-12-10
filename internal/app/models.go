package app

import (
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/softsrv/light-party/internal/db"
)

// User is the application-owned user data exposed to callers outside the service layer.
type User struct {
	ID            uuid.UUID
	Email         string
	EmailVerified bool
	CreatedAt     time.Time
}

// Photo is the application-owned photo metadata exposed to the HTTP layer.
type Photo struct {
	ID          uuid.UUID
	ContentType string
	SizeBytes   int64
	CreatedAt   time.Time
}

// Session is the application-owned view of an active refresh-token session.
type Session struct {
	ID         uuid.UUID
	DeviceName *string
	IpAddress  *netip.Addr
	LastUsedAt time.Time
	CreatedAt  time.Time
}

func userFromDB(row db.User) User {
	return User{ID: row.ID, Email: row.Email, EmailVerified: row.EmailVerified, CreatedAt: row.CreatedAt.Time}
}

func photoFromDB(row db.Photo) Photo {
	return Photo{ID: row.ID, ContentType: row.ContentType, SizeBytes: row.SizeBytes, CreatedAt: row.CreatedAt.Time}
}

func sessionFromDB(row db.RefreshToken) Session {
	var ip *netip.Addr
	if row.IpAddress != nil {
		ip = row.IpAddress
	}
	var deviceName *string
	if row.DeviceName.Valid {
		name := row.DeviceName.String
		deviceName = &name
	}
	return Session{ID: row.ID, DeviceName: deviceName, IpAddress: ip, LastUsedAt: row.LastUsedAt.Time, CreatedAt: row.CreatedAt.Time}
}
