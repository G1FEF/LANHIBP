<?php
// Standalone adapter smoke test using the target Laravel project's vendor directory.
require $argv[1].'/autoload.php';
require __DIR__.'/LanPwnedVerifier.php';

use Illuminate\Container\Container;
use Illuminate\Http\Client\Factory;
use Illuminate\Support\Facades\Facade;
use Illuminate\Support\Facades\Http;
use Symfony\Component\HttpKernel\Exception\ServiceUnavailableHttpException;

$app = Container::getInstance();
Facade::setFacadeApplication($app);
$app->instance('config', new Illuminate\Config\Repository(['services'=>['lanhibp'=>['url'=>'https://mirror.example']]]));
$app->instance(Factory::class, new Factory());
Http::preventStrayRequests();
Http::fake(['https://mirror.example/v1/check' => Http::sequence()
    ->push(['possibly_pwned'=>true])
    ->push(['possibly_pwned'=>false])
    ->push(['possibly_pwned'=>'false'])
    ->push([],503)]);
$v = new App\Services\LanPwnedVerifier();
$data = ['value'=>'test string','threshold'=>0];
if ($v->verify($data) || !$v->verify($data)) {
    throw new Exception('Incorrect decision');
}
for ($i=0;$i<2;$i++) {
    try {
        $v->verify($data);
        throw new Exception('Expected 503');
    } catch (ServiceUnavailableHttpException) {}
}
foreach (Http::recorded() as [$r]) {
    if ($r->body() !== sha1($data['value']) || $r->method() !== 'POST' || !$r->hasHeader('Content-Type','text/plain')) {
        throw new Exception('Incorrect request');
    }
}
echo "Laravel adapter checks passed\n";
