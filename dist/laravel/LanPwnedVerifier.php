<?php

declare(strict_types=1);

namespace App\Services;

use Illuminate\Contracts\Validation\UncompromisedVerifier;
use Illuminate\Http\Client\ConnectionException;
use Illuminate\Support\Facades\Http;
use LogicException;
use Symfony\Component\HttpKernel\Exception\ServiceUnavailableHttpException;

final class LanPwnedVerifier implements UncompromisedVerifier
{
    public function verify(#[\SensitiveParameter] $data): bool
    {
        if (($data['threshold'] ?? 0) !== 0) {
            throw new LogicException('Ribbon does not store occurrence counts.');
        }
        $password = (string) ($data['value'] ?? '');
        if ($password === '') {
            return false;
        }

        $url = config('services.lanhibp.url');
        if (!is_string($url) || !str_starts_with($url, 'https://')) {
            throw new LogicException('Configure an HTTPS LANHIBP_URL.');
        }

        try {
            $response = Http::withoutRedirecting()
                ->connectTimeout(1)
                ->timeout(3)
                ->acceptJson()
                ->withBody(sha1($password), 'text/plain')
                ->post(rtrim($url, '/').'/v1/check');

            $match = $response->json('possibly_pwned');
            if ($response->ok() && is_bool($match)) {
                return !$match;
            }
        } catch (ConnectionException) {
            // Avoid forwarding an exception containing HTTP request details.
        }

        throw new ServiceUnavailableHttpException(60, 'Password checks temporarily unavailable.');
    }
}
