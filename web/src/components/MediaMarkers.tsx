import { useState } from 'react'
import * as api from '../api'
import { baseName, type MediaMarker } from '../toolDisplay'

function MediaItem({ marker, projectId }: { marker: MediaMarker; projectId?: string }) {
  const [failed, setFailed] = useState(false)
  const url = projectId ? api.projectMediaUrl(projectId, marker.path) : ''
  const label = marker.title || baseName(marker.path)
  const alt = marker.alt || label

  if (!url || failed) {
    return (
      <figure className="tool-media-card failed">
        <div className="tool-media-fallback" role="alert">
          {failed ? 'Unable to load media: ' : 'Media preview unavailable: '}
          <code>{marker.path}</code>
        </div>
        {(marker.title || marker.caption) && (
          <figcaption className="tool-media-caption">
            {marker.title && <strong>{marker.title}</strong>}
            {marker.caption && <span>{marker.caption}</span>}
          </figcaption>
        )}
      </figure>
    )
  }

  return (
    <figure className={`tool-media-card ${marker.type}`}>
      {marker.type === 'audio' ? (
        <div className="tool-media-audio">
          <div className="tool-media-audio-label">{label}</div>
          <audio controls preload="metadata" src={url} onError={() => setFailed(true)}>
            <a href={url}>Download audio</a>
          </audio>
        </div>
      ) : marker.type === 'video' ? (
        <div className="tool-media-video-wrap">
          <video
            className="tool-media-video"
            src={url}
            controls
            preload="metadata"
            playsInline
            aria-label={alt}
            onError={() => setFailed(true)}
          >
            <a href={url}>Open video</a>
          </video>
        </div>
      ) : (
        <a
          className="tool-media-link"
          href={url}
          target="_blank"
          rel="noreferrer"
          title={`Open ${label} in a new tab`}
        >
          <img
            className="tool-media-image"
            src={url}
            alt={alt}
            loading="lazy"
            onError={() => setFailed(true)}
          />
        </a>
      )}
      {(marker.title || marker.caption) && (
        <figcaption className="tool-media-caption">
          {marker.title && <strong>{marker.title}</strong>}
          {marker.caption && <span>{marker.caption}</span>}
        </figcaption>
      )}
    </figure>
  )
}

export function MediaGallery({
  markers,
  projectId
}: {
  markers: MediaMarker[]
  projectId?: string
}) {
  if (markers.length === 0) return null
  return (
    <div className="tool-media-gallery" aria-label="Media preview">
      {markers.map((marker, index) => (
        <MediaItem key={`${marker.type}:${marker.path}:${index}`} marker={marker} projectId={projectId} />
      ))}
    </div>
  )
}
